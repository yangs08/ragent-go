package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/gin-gonic/gin"

	"ragent-go/internal/agent"
	"ragent-go/internal/common"
	"ragent-go/internal/define"
	"ragent-go/internal/service"
)

type fakeRunner struct {
	fn func(ctx context.Context, messages []*schema.Message, emit agent.EventSink) (*agent.RunResult, error)
}

func (f *fakeRunner) RunMessages(ctx context.Context, messages []*schema.Message, emit agent.EventSink) (*agent.RunResult, error) {
	return f.fn(ctx, messages, emit)
}

func injectUser(userID string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request = c.Request.WithContext(common.WithUser(c.Request.Context(), define.User{ID: userID, Username: userID}))
		c.Next()
	}
}

func TestAgentController_PreStreamValidationReturnsJSONResult(t *testing.T) {
	svc, err := service.NewAgentChatService(&fakeRunner{
		fn: func(context.Context, []*schema.Message, agent.EventSink) (*agent.RunResult, error) {
			t.Fatal("runner must not be invoked on invalid query")
			return nil, nil
		},
	}, define.AgentEngineMeta{Framework: "Eino"})
	if err != nil {
		t.Fatal(err)
	}
	ctrl := NewAgentController(svc)
	r := gin.New()
	r.GET("/agent/v1/chat", injectUser("alice"), ctrl.Chat)

	longQuestion := strings.Repeat("问", define.MaxAgentQuestionRunes+1)
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"missing question", ""},
		{"blank question", "?question=%20%20"},
		{"too long question", "?question=" + url.QueryEscape(longQuestion)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/agent/v1/chat"+tc.query, nil))
			if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Fatalf("expected JSON error before SSE, got Content-Type=%q body=%q", ct, w.Body.String())
			}
			var res define.Result
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
				t.Fatalf("unmarshal result: %v", err)
			}
			if w.Code != http.StatusOK || res.Code != define.CodeClientError {
				t.Fatalf("unexpected pre-stream error: status=%d res=%+v", w.Code, res)
			}
		})
	}
}

func TestAgentController_ChatSSEProtocolAndMeta(t *testing.T) {
	svc, err := service.NewAgentChatService(&fakeRunner{
		fn: func(_ context.Context, _ []*schema.Message, emit agent.EventSink) (*agent.RunResult, error) {
			_ = emit(agent.Event{Type: "text_delta", Content: "请提供订单编号"})
			_ = emit(agent.Event{Type: "answer", Content: "请提供订单编号"})
			return &agent.RunResult{
				Answer:   "请提供订单编号",
				Messages: []*schema.Message{schema.AssistantMessage("请提供订单编号", nil)},
			}, nil
		},
	}, define.AgentEngineMeta{
		Framework:     "Eino",
		Model:         "deepseek-chat",
		MaxIters:      4,
		Capabilities:  []string{"streaming", "multi_turn", "tools", "stop"},
		ToolProvider:  "local_demo",
		MCPConfigured: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctrl := NewAgentController(svc)
	r := gin.New()
	r.GET("/agent/v1/meta", injectUser("alice"), ctrl.Meta)
	r.GET("/agent/v1/chat", injectUser("alice"), ctrl.Chat)

	// 1. 验证 /agent/v1/meta 诚实返回 Eino 能力。
	wMeta := httptest.NewRecorder()
	r.ServeHTTP(wMeta, httptest.NewRequest(http.MethodGet, "/agent/v1/meta", nil))
	var metaRes struct {
		Code string                 `json:"code"`
		Data define.AgentEngineMeta `json:"data"`
	}
	if err := json.Unmarshal(wMeta.Body.Bytes(), &metaRes); err != nil {
		t.Fatal(err)
	}
	if metaRes.Code != define.CodeSuccess || metaRes.Data.Framework != "Eino" || metaRes.Data.MCPConfigured {
		t.Fatalf("unexpected meta response: %+v", metaRes)
	}

	// 2. 验证 /agent/v1/chat 输出符合契约的 SSE 帧，且 done 为原始 [DONE]。
	wChat := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/agent/v1/chat?question="+url.QueryEscape("帮我查订单"), nil)
	r.ServeHTTP(wChat, req)

	if ct := wChat.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}
	if cc := wChat.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("expected Cache-Control no-store, got %q", cc)
	}
	body := wChat.Body.String()
	for _, snippet := range []string{
		"event: meta\ndata: {",
		"event: message\ndata: {\"type\":\"answer\",\"delta\":\"请提供订单编号\"}\n\n",
		"event: finish\ndata: {",
		"\"messageStatus\":\"NORMAL\"",
		"event: done\ndata: [DONE]\n\n",
	} {
		if !strings.Contains(body, snippet) {
			t.Fatalf("SSE stream missing %q\nfull body:\n%s", snippet, body)
		}
	}
}
