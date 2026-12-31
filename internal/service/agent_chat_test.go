package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/cloudwego/eino/schema"

	"ragent-go/internal/agent"
	"ragent-go/internal/common"
	"ragent-go/internal/define"
)

type stubAgentRunner struct {
	run func(ctx context.Context, messages []*schema.Message, emit agent.EventSink) (*agent.RunResult, error)
}

func (s *stubAgentRunner) RunMessages(ctx context.Context, messages []*schema.Message, emit agent.EventSink) (*agent.RunResult, error) {
	return s.run(ctx, messages, emit)
}

func userCtx(id string) context.Context {
	return common.WithUser(context.Background(), define.User{ID: id, Username: id})
}

func TestAgentChatService_MultiTurnStreamingAndUserIsolation(t *testing.T) {
	var seenHistoryLens []int
	runner := &stubAgentRunner{
		run: func(_ context.Context, messages []*schema.Message, emit agent.EventSink) (*agent.RunResult, error) {
			seenHistoryLens = append(seenHistoryLens, len(messages))
			if err := emit(agent.Event{Type: "tool_call", Tool: "get_order", CallID: "call-1"}); err != nil {
				return nil, err
			}
			if err := emit(agent.Event{Type: "tool_result", Tool: "get_order", CallID: "call-1", Result: json.RawMessage(`{"status":"paid"}`)}); err != nil {
				return nil, err
			}
			if err := emit(agent.Event{Type: "text_delta", Content: "订单已支付"}); err != nil {
				return nil, err
			}
			if err := emit(agent.Event{Type: "answer", Content: "订单已支付"}); err != nil {
				return nil, err
			}
			return &agent.RunResult{
				Answer: "订单已支付",
				Messages: []*schema.Message{
					{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "call-1", Function: schema.FunctionCall{Name: "get_order", Arguments: `{"order_id":"A100"}`}}}},
					schema.ToolMessage(`{"status":"paid"}`, "call-1"),
					schema.AssistantMessage("订单已支付", nil),
				},
			}, nil
		},
	}

	svc, err := NewAgentChatService(runner, define.AgentEngineMeta{Framework: "Eino", Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}

	// 第一轮：alice 发起新会话。
	run1, err := svc.Prepare(userCtx("alice"), "查一下 A100", "")
	if err != nil {
		t.Fatalf("prepare turn 1: %v", err)
	}
	var frames []SSEFrame
	if err := run1.Execute(func(f SSEFrame) error {
		frames = append(frames, f)
		return nil
	}); err != nil {
		t.Fatalf("execute turn 1: %v", err)
	}

	wantEvents := []string{
		define.AgentSSEEventMeta,
		define.AgentSSEEventBlock,
		define.AgentSSEEventBlock,
		define.AgentSSEEventMessage,
		define.AgentSSEEventFinish,
		define.AgentSSEEventDone,
	}
	if len(frames) != len(wantEvents) {
		t.Fatalf("frame count mismatch: got %d, want %d (%+v)", len(frames), len(wantEvents), frames)
	}
	for i, want := range wantEvents {
		if frames[i].Event != want {
			t.Fatalf("frame[%d] event = %q, want %q", i, frames[i].Event, want)
		}
	}
	if frames[len(frames)-1].RawData != define.AgentSSEDonePayload {
		t.Fatalf("done frame must use raw [DONE], got %+v", frames[len(frames)-1])
	}
	finish := frames[4].Data.(define.AgentFinishPayload)
	if finish.MessageStatus != define.AgentMessageStatusNormal {
		t.Fatalf("unexpected finish status: %+v", finish)
	}

	// 身份隔离：bob 不能访问 alice 的 conversationId。
	if _, err := svc.Prepare(userCtx("bob"), "偷看会话", run1.ConversationID); err == nil {
		t.Fatal("expected bob to be rejected when reusing alice conversationId")
	}

	// 第二轮：alice 续聊，应携带上一轮 4 条完整配对消息 + 本轮 user 消息 = 5 条。
	run2, err := svc.Prepare(userCtx("alice"), "它能退货吗", run1.ConversationID)
	if err != nil {
		t.Fatalf("prepare turn 2: %v", err)
	}
	if err := run2.Execute(func(SSEFrame) error { return nil }); err != nil {
		t.Fatalf("execute turn 2: %v", err)
	}
	if len(seenHistoryLens) != 2 || seenHistoryLens[0] != 1 || seenHistoryLens[1] != 5 {
		t.Fatalf("unexpected multi-turn history lengths: %v", seenHistoryLens)
	}
}

func TestAgentChatService_StopOwnershipAndConcurrencyLock(t *testing.T) {
	started := make(chan struct{})
	runner := &stubAgentRunner{
		run: func(ctx context.Context, _ []*schema.Message, _ agent.EventSink) (*agent.RunResult, error) {
			close(started)
			<-ctx.Done()
			return &agent.RunResult{}, ctx.Err()
		},
	}

	svc, err := NewAgentChatService(runner, define.AgentEngineMeta{Framework: "Eino"})
	if err != nil {
		t.Fatal(err)
	}

	run, err := svc.Prepare(userCtx("alice"), "耗时任务", "")
	if err != nil {
		t.Fatal(err)
	}

	// 同会话并发占用：alice 在第一轮未结束时再次提交同会话应被拒绝。
	if _, err := svc.Prepare(userCtx("alice"), "并发重入", run.ConversationID); err == nil {
		t.Fatal("expected concurrent run on same conversation to be rejected")
	}

	doneCh := make(chan []SSEFrame, 1)
	go func() {
		var got []SSEFrame
		_ = run.Execute(func(f SSEFrame) error {
			got = append(got, f)
			return nil
		})
		doneCh <- got
	}()
	<-started

	// 跨用户停止校验：bob 尝试停止 alice 的任务必须失败。
	if err := svc.Stop(userCtx("bob"), run.TaskID); err == nil {
		t.Fatal("expected bob Stop on alice task to fail")
	}

	// 本人停止：alice 成功取消。
	if err := svc.Stop(userCtx("alice"), run.TaskID); err != nil {
		t.Fatalf("alice stop own task failed: %v", err)
	}

	frames := <-doneCh
	if len(frames) != 3 || frames[0].Event != define.AgentSSEEventMeta || frames[1].Event != define.AgentSSEEventCancel || frames[2].Event != define.AgentSSEEventDone {
		t.Fatalf("unexpected cancel frames: %+v", frames)
	}
	if frames[2].RawData != define.AgentSSEDonePayload {
		t.Fatalf("expected raw [DONE] sentinel after cancel, got %+v", frames[2])
	}

	// 取消后释放会话占用且不污染历史，alice 可以重新发起新一轮。
	nextRun, err := svc.Prepare(userCtx("alice"), "重新提问", run.ConversationID)
	if err != nil {
		t.Fatalf("expected conversation released after cancel: %v", err)
	}
	if len(nextRun.inputMessages) != 1 {
		t.Fatalf("cancelled turn must not append partial history, got %d messages", len(nextRun.inputMessages))
	}
	nextRun.Release()
}

func TestAgentChatService_FailureEmitsInterruptedAndPreservesCleanHistory(t *testing.T) {
	runner := &stubAgentRunner{
		run: func(_ context.Context, _ []*schema.Message, emit agent.EventSink) (*agent.RunResult, error) {
			_ = emit(agent.Event{Type: "text_delta", Content: "半截正文"})
			return &agent.RunResult{Answer: "半截正文"}, errors.Join(agent.ErrToolBudget)
		},
	}

	svc, err := NewAgentChatService(runner, define.AgentEngineMeta{Framework: "Eino"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := svc.Prepare(userCtx("alice"), "触发预算上限", "")
	if err != nil {
		t.Fatal(err)
	}

	var frames []SSEFrame
	err = run.Execute(func(f SSEFrame) error {
		frames = append(frames, f)
		return nil
	})
	if !errors.Is(err, agent.ErrToolBudget) {
		t.Fatalf("expected ErrToolBudget returned, got %v", err)
	}
	if len(frames) != 5 {
		t.Fatalf("expected meta+delta+error+finish+done (5 frames), got %d: %+v", len(frames), frames)
	}
	errDelta := frames[2].Data.(define.AgentMessageDelta)
	finish := frames[3].Data.(define.AgentFinishPayload)
	if errDelta.Type != "error" || finish.MessageStatus != define.AgentMessageStatusInterrupted {
		t.Fatalf("failure must emit error delta and INTERRUPTED finish: delta=%+v finish=%+v", errDelta, finish)
	}
}
