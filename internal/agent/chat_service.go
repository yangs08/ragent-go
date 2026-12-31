package agent

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/eino/schema"

	"ragent-go/internal/agent/engine"
	"ragent-go/internal/define"
	"ragent-go/internal/pkg/ctxx"
)

// Runner 抽象多轮流式 Agent 执行器（生产为 *engine.Agent，测试可注入可控替身）。
type Runner interface {
	Run(ctx context.Context, messages []*schema.Message, emit engine.EventSink) (*engine.RunResult, error)
}

// SSEFrame 表示准备写出到 HTTP SSE 的单条协议帧；RawData 非空时按原文输出（如 [DONE]）。
type SSEFrame struct {
	Event   string
	Data    any
	RawData string
}

// SSEFrameSink 同步消费协议帧；返回非 nil 错误时立即终止当前 Agent 执行。
type SSEFrameSink func(SSEFrame) error

type conversationState struct {
	ID      string
	UserID  string
	Title   string
	History []*schema.Message
	Busy    bool
}

type runningTask struct {
	userID  string
	cancel  context.CancelFunc
	stopped *atomic.Bool
}

// ChatService 负责会话归属隔离、同会话并发占用保护、带属主校验的任务停止及 SSE 帧映射。
type ChatService struct {
	runner Runner
	meta   define.AgentEngineMeta

	mu            sync.Mutex
	conversations map[string]*conversationState
	tasks         map[string]*runningTask
}

func NewChatService(runner Runner, meta define.AgentEngineMeta) (*ChatService, error) {
	if runner == nil {
		return nil, errors.New("agent runner is required")
	}
	return &ChatService{
		runner:        runner,
		meta:          meta,
		conversations: make(map[string]*conversationState),
		tasks:         make(map[string]*runningTask),
	}, nil
}

// Meta 返回当前服务实际启用的引擎与能力清单。
func (s *ChatService) Meta() define.AgentEngineMeta {
	cp := s.meta
	cp.Capabilities = append([]string(nil), s.meta.Capabilities...)
	return cp
}

// ChatRun 表示一次已通过建流前校验、获得会话占用权和 taskId 的聊天任务。
type ChatRun struct {
	svc            *ChatService
	userID         string
	ConversationID string
	TaskID         string
	Title          string
	inputMessages  []*schema.Message
	runCtx         context.Context
	cancel         context.CancelFunc
	stopped        *atomic.Bool
	released       atomic.Bool
}

// Prepare 在提交 SSE 响应头之前完成用户身份、会话归属、并发占用检查与 taskId 分配。
func (s *ChatService) Prepare(ctx context.Context, question, conversationID string) (*ChatRun, error) {
	user, err := ctxx.RequireUser(ctx)
	if err != nil {
		return nil, err
	}
	question = strings.TrimSpace(question)
	conversationID = strings.TrimSpace(conversationID)

	s.mu.Lock()
	defer s.mu.Unlock()

	var conv *conversationState
	if conversationID == "" {
		conv = &conversationState{
			ID:     "conv_" + rand.Text(),
			UserID: user.ID,
			Title:  buildTitle(question),
		}
		s.conversations[conv.ID] = conv
	} else {
		existing, ok := s.conversations[conversationID]
		if !ok || existing.UserID != user.ID {
			return nil, define.ClientError("会话不存在或无权访问")
		}
		if existing.Busy {
			return nil, define.ClientError("当前会话正在回复中，请稍候")
		}
		conv = existing
	}

	conv.Busy = true
	taskID := "task_" + rand.Text()
	runCtx, cancel := context.WithCancel(ctx)
	stopped := &atomic.Bool{}
	s.tasks[taskID] = &runningTask{userID: user.ID, cancel: cancel, stopped: stopped}

	input := make([]*schema.Message, len(conv.History)+1)
	copy(input, conv.History)
	input[len(conv.History)] = schema.UserMessage(question)

	return &ChatRun{
		svc:            s,
		userID:         user.ID,
		ConversationID: conv.ID,
		TaskID:         taskID,
		Title:          conv.Title,
		inputMessages:  input,
		runCtx:         runCtx,
		cancel:         cancel,
		stopped:        stopped,
	}, nil
}

// Release 释放任务注册项、取消上下文和同会话占用锁，可幂等调用。
func (r *ChatRun) Release() {
	if !r.released.CompareAndSwap(false, true) {
		return
	}
	r.cancel()
	r.svc.mu.Lock()
	delete(r.svc.tasks, r.TaskID)
	if conv, ok := r.svc.conversations[r.ConversationID]; ok {
		conv.Busy = false
	}
	r.svc.mu.Unlock()
}

// Stop 按当前登录用户校验任务属主并触发取消，禁止跨用户停止他人任务。
func (s *ChatService) Stop(ctx context.Context, taskID string) error {
	user, err := ctxx.RequireUser(ctx)
	if err != nil {
		return err
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return define.ClientError("请求参数不合法")
	}

	s.mu.Lock()
	task, ok := s.tasks[taskID]
	if !ok || task.userID != user.ID {
		s.mu.Unlock()
		return define.ClientError("任务不存在或无权停止")
	}
	task.stopped.Store(true)
	cancel := task.cancel
	s.mu.Unlock()

	cancel()
	return nil
}

// Execute 运行 Eino Agent 并将内部事件翻译为标准 SSE 帧：meta -> (block/message)* -> (finish|cancel) -> done([DONE])。
func (r *ChatRun) Execute(emit SSEFrameSink) error {
	defer r.Release()

	started := time.Now()
	if err := emit(SSEFrame{
		Event: define.AgentSSEEventMeta,
		Data:  define.AgentMetaPayload{ConversationID: r.ConversationID, TaskID: r.TaskID},
	}); err != nil {
		return err
	}

	toolStartedAt := make(map[string]time.Time)
	var writeFailed bool

	safeEmit := func(frame SSEFrame) error {
		if err := emit(frame); err != nil {
			writeFailed = true
			return err
		}
		return nil
	}

	result, err := r.svc.runner.Run(r.runCtx, r.inputMessages, func(ev engine.Event) error {
		switch ev.Type {
		case "text_delta":
			if ev.Content == "" {
				return nil
			}
			return safeEmit(SSEFrame{
				Event: define.AgentSSEEventMessage,
				Data:  define.AgentMessageDelta{Type: "answer", Delta: ev.Content},
			})
		case "tool_call":
			now := time.Now()
			toolStartedAt[ev.CallID] = now
			startedMs := now.UnixMilli()
			return safeEmit(SSEFrame{
				Event: define.AgentSSEEventBlock,
				Data: define.AgentBlockPayload{
					Kind:           "tool",
					At:             now.Format(time.RFC3339),
					Name:           ev.Tool,
					DisplayName:    ev.Tool,
					Status:         "running",
					ToolCallID:     ev.CallID,
					StartedAt:      &startedMs,
					DurationSource: "tool",
				},
			})
		case "tool_result":
			now := time.Now()
			endedMs := now.UnixMilli()
			var startedMsPtr, durationMsPtr *int64
			if st, ok := toolStartedAt[ev.CallID]; ok {
				sMs := st.UnixMilli()
				dur := now.Sub(st).Milliseconds()
				startedMsPtr = &sMs
				durationMsPtr = &dur
				delete(toolStartedAt, ev.CallID)
			}
			okFlag := true
			return safeEmit(SSEFrame{
				Event: define.AgentSSEEventBlock,
				Data: define.AgentBlockPayload{
					Kind:           "tool",
					At:             now.Format(time.RFC3339),
					Name:           ev.Tool,
					DisplayName:    ev.Tool,
					Status:         "done",
					Result:         string(ev.Result),
					OK:             &okFlag,
					ToolCallID:     ev.CallID,
					StartedAt:      startedMsPtr,
					EndedAt:        &endedMs,
					DurationMs:     durationMsPtr,
					DurationSource: "tool",
				},
			})
		default:
			return nil
		}
	})

	durationMs := time.Since(started).Milliseconds()
	if writeFailed {
		return err
	}

	if err != nil {
		if r.stopped.Load() || errors.Is(err, context.Canceled) {
			_ = emit(SSEFrame{
				Event: define.AgentSSEEventCancel,
				Data:  define.AgentCancelPayload{MessageStatus: define.AgentMessageStatusInterrupted, DurationMs: durationMs},
			})
			_ = emit(SSEFrame{Event: define.AgentSSEEventDone, RawData: define.AgentSSEDonePayload})
			return nil
		}

		errMsg := "本次回复已中断，请稍后重试"
		if errors.Is(err, engine.ErrToolBudget) {
			errMsg = "工具调用次数达到上限，本次回复已中断"
		} else if errors.Is(err, context.DeadlineExceeded) {
			errMsg = "本次回复超时，请稍后重试"
		}
		_ = emit(SSEFrame{
			Event: define.AgentSSEEventMessage,
			Data:  define.AgentMessageDelta{Type: "error", Delta: errMsg},
		})
		_ = emit(SSEFrame{
			Event: define.AgentSSEEventFinish,
			Data: define.AgentFinishPayload{
				MessageID:     "msg_" + rand.Text(),
				Title:         r.Title,
				MessageStatus: define.AgentMessageStatusInterrupted,
				DurationMs:    durationMs,
			},
		})
		_ = emit(SSEFrame{Event: define.AgentSSEEventDone, RawData: define.AgentSSEDonePayload})
		return err
	}

	r.svc.mu.Lock()
	if conv, ok := r.svc.conversations[r.ConversationID]; ok && conv.UserID == r.userID {
		conv.History = append(r.inputMessages, result.Messages...)
	}
	r.svc.mu.Unlock()

	if err := emit(SSEFrame{
		Event: define.AgentSSEEventFinish,
		Data: define.AgentFinishPayload{
			MessageID:     "msg_" + rand.Text(),
			Title:         r.Title,
			MessageStatus: define.AgentMessageStatusNormal,
			DurationMs:    durationMs,
		},
	}); err != nil {
		return err
	}
	return emit(SSEFrame{Event: define.AgentSSEEventDone, RawData: define.AgentSSEDonePayload})
}

func buildTitle(question string) string {
	runes := []rune(strings.TrimSpace(question))
	if len(runes) > 30 {
		return string(runes[:30])
	}
	return string(runes)
}
