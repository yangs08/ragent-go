package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/gin-gonic/gin"

	"ragent-go/internal/agent/engine"
	"ragent-go/internal/define"
	"ragent-go/internal/pkg/ctxx"
	"ragent-go/internal/pkg/httpx"
)

type stubRunner struct {
	fn func(ctx context.Context, messages []*schema.Message, emit engine.EventSink) (*engine.RunResult, error)
}

func (s *stubRunner) Run(ctx context.Context, messages []*schema.Message, emit engine.EventSink) (*engine.RunResult, error) {
	return s.fn(ctx, messages, emit)
}

func withUser(id string) context.Context {
	return ctxx.WithUser(context.Background(), define.User{ID: id, Username: id})
}

func TestChatService_MultiTurnUserIsolationAndStopOwnership(t *testing.T) {
	var seenLens []int
	svc, err := NewChatService(&stubRunner{
		fn: func(_ context.Context, messages []*schema.Message, emit engine.EventSink) (*engine.RunResult, error) {
			seenLens = append(seenLens, len(messages))
			_ = emit(engine.Event{Type: "tool_call", Tool: "get_order", CallID: "c1"})
			_ = emit(engine.Event{Type: "tool_result", Tool: "get_order", CallID: "c1", Result: json.RawMessage(`{"status":"paid"}`)})
			_ = emit(engine.Event{Type: "text_delta", Content: "已支付"})
			return &engine.RunResult{
				Answer: "已支付",
				Messages: []*schema.Message{
					{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "c1", Function: schema.FunctionCall{Name: "get_order", Arguments: `{"order_id":"A100"}`}}}},
					schema.ToolMessage(`{"status":"paid"}`, "c1"),
					schema.AssistantMessage("已支付", nil),
				},
			}, nil
		},
	}, define.AgentEngineMeta{Framework: "Eino", Model: "test"})
	if err != nil {
		t.Fatal(err)
	}

	run1, err := svc.Prepare(withUser("alice"), "查 A100", "")
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	if err := run1.Execute(func(f SSEFrame) error {
		events = append(events, f.Event)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(events, ",") != "meta,block,block,message,finish,done" {
		t.Fatalf("unexpected event sequence: %v", events)
	}

	// 跨用户会话隔离：bob 不能续聊 alice 的会话。
	if _, err := svc.Prepare(withUser("bob"), "窃取", run1.ConversationID); err == nil {
		t.Fatal("expected bob to be rejected on alice conversation")
	}

	// alice 第二轮应携带 4 条上一轮消息 + 1 条新问题 = 5 条。
	run2, err := svc.Prepare(withUser("alice"), "能退吗", run1.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	if err := run2.Execute(func(SSEFrame) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(seenLens) != 2 || seenLens[0] != 1 || seenLens[1] != 5 {
		t.Fatalf("unexpected history lengths: %v", seenLens)
	}

	// 取消属主与并发占用校验。
	started := make(chan struct{})
	svc2, _ := NewChatService(&stubRunner{
		fn: func(ctx context.Context, _ []*schema.Message, _ engine.EventSink) (*engine.RunResult, error) {
			close(started)
			<-ctx.Done()
			return &engine.RunResult{}, ctx.Err()
		},
	}, define.AgentEngineMeta{Framework: "Eino"})
	r, err := svc2.Prepare(withUser("alice"), "长任务", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc2.Prepare(withUser("alice"), "并发重入", r.ConversationID); err == nil {
		t.Fatal("expected busy conversation rejection")
	}
	done := make(chan []SSEFrame, 1)
	go func() {
		var fs []SSEFrame
		_ = r.Execute(func(f SSEFrame) error { fs = append(fs, f); return nil })
		done <- fs
	}()
	<-started
	if err := svc2.Stop(withUser("bob"), r.TaskID); err == nil {
		t.Fatal("bob must not stop alice task")
	}
	if err := svc2.Stop(withUser("alice"), r.TaskID); err != nil {
		t.Fatalf("alice stop failed: %v", err)
	}
	fs := <-done
	if len(fs) != 3 || fs[1].Event != define.AgentSSEEventCancel || fs[2].RawData != define.AgentSSEDonePayload {
		t.Fatalf("unexpected cancel frames: %+v", fs)
	}
}

func TestHandler_PreStreamValidationAndSSEWireFormat(t *testing.T) {
	httpx.RegisterValidators()
	gin.SetMode(gin.TestMode)

	svc, _ := NewChatService(&stubRunner{
		fn: func(_ context.Context, _ []*schema.Message, emit engine.EventSink) (*engine.RunResult, error) {
			_ = emit(engine.Event{Type: "text_delta", Content: "请提供订单编号"})
			return &engine.RunResult{Answer: "请提供订单编号", Messages: []*schema.Message{schema.AssistantMessage("请提供订单编号", nil)}}, nil
		},
	}, define.AgentEngineMeta{Framework: "Eino", Model: "deepseek-chat", MaxIters: 4, Capabilities: []string{"streaming"}})

	h := NewHandler(svc, nil)
	r := gin.New()
	injectAlice := func(c *gin.Context) {
		c.Request = c.Request.WithContext(ctxx.WithUser(c.Request.Context(), define.User{ID: "alice"}))
		c.Next()
	}
	g := r.Group("", injectAlice)
	h.RegisterRoutes(g, g)

	// 1. 建流前非法参数返回 JSON Result（HTTP 200 + A000001）。
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, httptest.NewRequest(http.MethodGet, "/agent/v1/chat?question=%20%20", nil))
	if !strings.HasPrefix(wBad.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected JSON before SSE, got %q", wBad.Header().Get("Content-Type"))
	}
	var res define.Result
	_ = json.Unmarshal(wBad.Body.Bytes(), &res)
	if res.Code != define.CodeClientError {
		t.Fatalf("expected A000001, got %+v", res)
	}

	// 2. 正常流式响应格式与原始 [DONE]。
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, httptest.NewRequest(http.MethodGet, "/agent/v1/chat?question="+url.QueryEscape("查订单"), nil))
	if !strings.HasPrefix(wOK.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", wOK.Header().Get("Content-Type"))
	}
	body := wOK.Body.String()
	for _, want := range []string{
		"event: meta\ndata: {",
		"event: message\ndata: {\"type\":\"answer\",\"delta\":\"请提供订单编号\"}\n\n",
		"\"messageStatus\":\"NORMAL\"",
		"event: done\ndata: [DONE]\n\n",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("SSE body missing %q:\n%s", want, body)
		}
	}

	// 3. 失败场景走 error 增量 + INTERRUPTED finish。
	svcFail, _ := NewChatService(&stubRunner{
		fn: func(_ context.Context, _ []*schema.Message, _ engine.EventSink) (*engine.RunResult, error) {
			return &engine.RunResult{}, errors.Join(engine.ErrToolBudget)
		},
	}, define.AgentEngineMeta{Framework: "Eino"})
	rFail := gin.New()
	gFail := rFail.Group("", injectAlice)
	NewHandler(svcFail, nil).RegisterRoutes(gFail, gFail)
	wFail := httptest.NewRecorder()
	rFail.ServeHTTP(wFail, httptest.NewRequest(http.MethodGet, "/agent/v1/chat?question=test", nil))
	if !strings.Contains(wFail.Body.String(), `"type":"error"`) || !strings.Contains(wFail.Body.String(), `"messageStatus":"INTERRUPTED"`) {
		t.Fatalf("unexpected failure SSE body:\n%s", wFail.Body.String())
	}
}
