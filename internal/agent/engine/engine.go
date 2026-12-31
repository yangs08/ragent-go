package engine

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"

	"ragent-go/internal/define"
)

var (
	ErrRunFailed  = errors.New("agent execution failed; check provider tool support and execution limits")
	ErrNoAnswer   = errors.New("agent returned no final text answer")
	ErrToolBudget = errors.New("agent tool call budget exhausted")
)

// Event 是执行引擎向业务层发出的纯粹流式轨迹事件：text_delta | tool_call | tool_result。
// 最终完整答案与配对消息由 RunResult 返回，不再重复发出冗余快照事件。
type Event struct {
	Type      string          `json:"type"`
	MessageID string          `json:"message_id,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	CallID    string          `json:"tool_call_id,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Content   string          `json:"content,omitempty"`
}

// EventSink 同步按序消费事件；返回错误立即中断本轮执行，Run 返回后绝不再调用。
type EventSink func(Event) error

// Definition 是服务端受控的 Agent 人设与能力配置，绝不来自客户端请求或模型输入。
type Definition struct {
	Name              string
	Description       string
	Instruction       string
	ExposeToolResults bool
}

// RunResult 的 Messages 仅在整轮成功时包含本轮新增的完整配对消息（不含输入历史）。
type RunResult struct {
	Messages []*schema.Message
	Answer   string
}

// Agent 封装 CloudWeGo Eino ADK（ChatModelAgent + Runner）的单轮多步 ReAct 流式执行。
type Agent struct {
	model      einomodel.BaseChatModel
	tools      []tool.InvokableTool
	definition Definition
	cfg        define.AgentConfig
}

func New(model einomodel.BaseChatModel, tools []tool.InvokableTool, definition Definition, cfg define.AgentConfig) (*Agent, error) {
	if model == nil {
		return nil, errors.New("agent model is required")
	}
	if strings.TrimSpace(definition.Name) == "" || strings.TrimSpace(definition.Instruction) == "" {
		return nil, errors.New("agent name and instruction are required")
	}
	return &Agent{
		model:      model,
		tools:      append([]tool.InvokableTool(nil), tools...),
		definition: definition,
		cfg:        cfg,
	}, nil
}

// Run 是唯一的流式执行主线：接收调用方管理的完整多轮历史（末条须为当前用户问题），
// 通过 Eino ADK Runner 驱动 ReAct 循环并实时向 emit 推送 text_delta / tool_call / tool_result。
func (a *Agent) Run(ctx context.Context, messages []*schema.Message, emit EventSink) (*RunResult, error) {
	result := &RunResult{}
	if emit == nil {
		return result, errors.New("agent event sink is required")
	}
	if err := validateMessages(messages); err != nil {
		return result, err
	}
	// 深拷贝输入历史，避免 Eino ADK 为消息补充元数据时改写调用方持有的数据。
	raw, err := json.Marshal(messages)
	if err != nil {
		return result, errors.New("agent history cannot be copied")
	}
	var input []*schema.Message
	if err := json.Unmarshal(raw, &input); err != nil {
		return result, errors.New("agent history cannot be copied")
	}

	ctx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return result, err
	}

	budget := &toolBudget{limit: int32(a.cfg.MaxToolCalls)}
	tools := make([]tool.BaseTool, 0, len(a.tools))
	names := make(map[string]bool, len(a.tools))
	for _, t := range a.tools {
		if t == nil {
			return result, ErrRunFailed
		}
		info, err := t.Info(ctx)
		if err != nil || info == nil || strings.TrimSpace(info.Name) == "" || names[info.Name] {
			return result, ErrRunFailed
		}
		names[info.Name] = true
		tools = append(tools, &budgetedTool{InvokableTool: t, budget: budget})
	}

	adkAgent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:          a.definition.Name,
		Description:   a.definition.Description,
		Instruction:   a.definition.Instruction,
		Model:         a.model,
		MaxIterations: a.cfg.MaxIterations,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{Tools: tools},
		},
	})
	if err != nil {
		return result, a.safeError(ctx, budget, "create agent", err)
	}

	runner := adk.NewRunner(ctx, adk.RunnerConfig{Agent: adkAgent, EnableStreaming: true})
	events := runner.Run(ctx, input)

	pending := make(map[string]string)
	var completed []*schema.Message
	var answer string

	for {
		event, ok := events.Next()
		if !ok {
			break
		}
		if event.Err != nil {
			return result, a.safeError(ctx, budget, "run agent", event.Err)
		}
		if event.Output == nil || event.Output.MessageOutput == nil {
			continue
		}
		output := event.Output.MessageOutput
		messageID := rand.Text()
		if output.Role == schema.Assistant {
			result.Answer = ""
		}

		var sinkErr error
		message, err := consumeMessage(ctx, output, func(text string) error {
			result.Answer += text
			sinkErr = emit(Event{Type: "text_delta", MessageID: messageID, Content: text})
			return sinkErr
		})
		if err != nil {
			if sinkErr != nil {
				return result, sinkErr
			}
			return result, a.safeError(ctx, budget, "read agent message", err)
		}
		if message == nil {
			continue
		}
		completed = append(completed, message)

		if message.Role == schema.Tool {
			name, exists := pending[message.ToolCallID]
			if !exists {
				return result, ErrRunFailed
			}
			delete(pending, message.ToolCallID)

			var display json.RawMessage
			if a.definition.ExposeToolResults {
				display = []byte(message.Content)
				if !json.Valid(display) {
					display, _ = json.Marshal(message.Content)
				}
			}
			if err := emit(Event{Type: "tool_result", Tool: name, CallID: message.ToolCallID, Result: display}); err != nil {
				return result, err
			}
			continue
		}

		if message.Role != schema.Assistant {
			continue
		}
		// 工具名与参数可能跨流片到达，在合并完整消息后统一校验并通知。
		for _, call := range message.ToolCalls {
			if call.ID == "" || !names[call.Function.Name] || pending[call.ID] != "" {
				return result, ErrRunFailed
			}
			pending[call.ID] = call.Function.Name
			if err := emit(Event{Type: "tool_call", Tool: call.Function.Name, CallID: call.ID}); err != nil {
				return result, err
			}
		}
		if len(message.ToolCalls) == 0 && strings.TrimSpace(message.Content) != "" {
			answer = message.Content
		}
	}

	if err := ctx.Err(); err != nil {
		return result, err
	}
	if answer == "" {
		return result, ErrNoAnswer
	}
	if len(pending) != 0 {
		return result, ErrRunFailed
	}

	result.Answer = answer
	result.Messages = completed
	return result, nil
}

func (a *Agent) safeError(ctx context.Context, budget *toolBudget, operation string, cause error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if budget.exhausted.Load() {
		return ErrToolBudget
	}
	return define.ServerError(ErrRunFailed.Error(), operation, errors.Join(ErrRunFailed, cause))
}
