package service

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/eino/schema"

	"ragent-go/internal/agent"
	"ragent-go/internal/common"
	"ragent-go/internal/define"
)

// AgentRunner 抽象单次多轮流式执行，便于在真实 Eino Agent 与可控测试替身间切换。
type AgentRunner interface {
	RunMessages(ctx context.Context, messages []*schema.Message, emit agent.EventSink) (*agent.RunResult, error)
}

// SSEFrame 表示一条准备写出到 HTTP SSE 连接的协议帧。
// RawData 非空时直接按原始字符串写出（用于 done: [DONE]），否则对 Data 做 JSON 编码。
type SSEFrame struct {
	Event   string
	Data    any
	RawData string
}

// SSEFrameSink 同步消费协议帧；返回非 nil 错误时立即终止当前 Agent 执行。
type SSEFrameSink func(SSEFrame) error

type agentConversation struct {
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

// AgentChatService 负责可信用户会话归属校验、同会话并发占用保护、任务取消归属校验以及
// internal/agent 事件到 HTTP SSE 协议帧的映射。
// 当前使用进程内内存会话承接 A03 流式实验；后续接入数据库持久化时可替换为表存储。
type AgentChatService struct {
	runner AgentRunner
	meta   define.AgentEngineMeta

	mu            sync.Mutex
	conversations map[string]*agentConversation
	tasks         map[string]*runningTask
}

// NewAgentChatService 创建有实例依赖的 AgentChatService（Agent 实例和元信息随部署配置变化）。
func NewAgentChatService(runner AgentRunner, meta define.AgentEngineMeta) (*AgentChatService, error) {
	if runner == nil {
		return nil, errors.New("agent runner is required")
	}
	return &AgentChatService{
		runner:        runner,
		meta:          meta,
		conversations: make(map[string]*agentConversation),
		tasks:         make(map[string]*runningTask),
	}, nil
}

// Meta 返回当前服务实际启用的引擎信息，不虚报未实现能力。
func (s *AgentChatService) Meta() define.AgentEngineMeta {
	cp := s.meta
	cp.Capabilities = append([]string(nil), s.meta.Capabilities...)
	return cp
}

// ChatRun 表示一次已通过建流前校验、拿到会话占用权和 taskId 的聊天任务。
type ChatRun struct {
	svc            *AgentChatService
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

// Prepare 在建立 SSE 流之前完成用户校验、会话归属检查、同会话并发占用锁定和 taskId 分配。
// 失败时直接返回业务错误，由 Controller 输出 JSON Result，避免建流后再返回 JSON。
func (s *AgentChatService) Prepare(ctx context.Context, question, conversationID string) (*ChatRun, error) {
	user, err := common.RequireUser(ctx)
	if err != nil {
		return nil, err
	}
	question = strings.TrimSpace(question)
	conversationID = strings.TrimSpace(conversationID)

	s.mu.Lock()
	defer s.mu.Unlock()

	var conv *agentConversation
	if conversationID == "" {
		conv = &agentConversation{
			ID:     "conv_" + rand.Text(),
			UserID: user.ID,
			Title:  buildConversationTitle(question),
		}
		s.conversations[conv.ID] = conv
	} else {
		existing, ok := s.conversations[conversationID]
		// 非本人会话统一返回相同提示，避免泄露其他用户的 conversationId 是否存在。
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
	s.tasks[taskID] = &runningTask{
		userID:  user.ID,
		cancel:  cancel,
		stopped: stopped,
	}

	// 拷贝历史并追加本轮用户问题，避免运行期间暴露内部切片。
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

// Release 释放任务注册表项、取消上下文和同会话占用锁；可安全重复调用。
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

// Stop 按当前登录用户属主校验并停止指定任务；绝不允许跨用户停止他人任务。
func (s *AgentChatService) Stop(ctx context.Context, taskID string) error {
	user, err := common.RequireUser(ctx)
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

// Execute 运行 Eino Agent 并将内部事件实时翻译为符合 docs/api 契约的 SSE 帧序列：
// meta -> (block / message)* -> (finish | cancel) -> done([DONE])。
// 仅在整轮完整成功时把配对历史写回会话，失败或取消绝不污染后续轮次。
func (r *ChatRun) Execute(emit SSEFrameSink) error {
	defer r.Release()

	started := time.Now()
	if err := emit(SSEFrame{
		Event: define.AgentSSEEventMeta,
		Data: define.AgentMetaPayload{
			ConversationID: r.ConversationID,
			TaskID:         r.TaskID,
		},
	}); err != nil {
		return err
	}

	toolStartedAt := make(map[string]time.Time)
	var emittedTextDelta bool
	var writeFailed bool

	safeEmit := func(frame SSEFrame) error {
		if err := emit(frame); err != nil {
			writeFailed = true
			return err
		}
		return nil
	}

	result, err := r.svc.runner.RunMessages(r.runCtx, r.inputMessages, func(ev agent.Event) error {
		switch ev.Type {
		case "text_delta":
			if ev.Content == "" {
				return nil
			}
			emittedTextDelta = true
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
		case "answer":
			// 某些非流式替身只发 answer 快照不发 text_delta，此时补发一帧 message 保证客户端能收到正文。
			if !emittedTextDelta && ev.Content != "" {
				emittedTextDelta = true
				return safeEmit(SSEFrame{
					Event: define.AgentSSEEventMessage,
					Data:  define.AgentMessageDelta{Type: "answer", Delta: ev.Content},
				})
			}
			return nil
		default:
			return nil
		}
	})

	durationMs := time.Since(started).Milliseconds()

	// 连接已断开或底层写入失败时，不继续补发收尾帧。
	if writeFailed {
		return err
	}

	if err != nil {
		// 显式调用 /stop 或上游请求取消：走 cancel -> done([DONE]) 收尾。
		if r.stopped.Load() || errors.Is(err, context.Canceled) {
			_ = emit(SSEFrame{
				Event: define.AgentSSEEventCancel,
				Data: define.AgentCancelPayload{
					MessageStatus: define.AgentMessageStatusInterrupted,
					DurationMs:    durationMs,
				},
			})
			_ = emit(SSEFrame{Event: define.AgentSSEEventDone, RawData: define.AgentSSEDonePayload})
			return nil
		}

		// 其他失败（模型报错、超时、工具预算耗尽等）：发安全 error 增量 + INTERRUPTED finish + done，
		// 绝不把已输出的部分正文伪装成 NORMAL 完成。
		errMsg := "本次回复已中断，请稍后重试"
		if errors.Is(err, agent.ErrToolBudget) {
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

	// 整轮成功：将本轮用户输入与完整配对消息追加到当前用户的会话历史中。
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

func buildConversationTitle(question string) string {
	runes := []rune(strings.TrimSpace(question))
	if len(runes) > 30 {
		return string(runes[:30])
	}
	return string(runes)
}
