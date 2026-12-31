package define

// SSE 事件名称，与 docs/api/agent.openapi.json 及 docs/api/README.md 保持一致。
const (
	AgentSSEEventMeta    = "meta"
	AgentSSEEventMessage = "message"
	AgentSSEEventBlock   = "block"
	AgentSSEEventFinish  = "finish"
	AgentSSEEventCancel  = "cancel"
	AgentSSEEventDone    = "done"
	// AgentSSEDonePayload 为原始文本哨兵，非 JSON；客户端不得无条件 JSON.parse。
	AgentSSEDonePayload = "[DONE]"
)

// Agent 消息持久化状态。
const (
	AgentMessageStatusNormal      = "NORMAL"
	AgentMessageStatusInterrupted = "INTERRUPTED"
)

// Agent 聊天查询上限（按 Unicode 字符数计，对齐 Ragent 契约）。
const MaxAgentQuestionRunes = 500

// AgentChatQuery 对应 GET /agent/v1/chat 查询参数。
type AgentChatQuery struct {
	Question       string `form:"question" binding:"required,notblank"`
	ConversationID string `form:"conversationId"`
}

// AgentStopQuery 对应 POST /agent/v1/stop 查询参数。
type AgentStopQuery struct {
	TaskID string `form:"taskId" binding:"required,notblank"`
}

// AgentEngineMeta 对应 GET /agent/v1/meta，如实报告当前 Go/Eino 已实现能力。
type AgentEngineMeta struct {
	Framework     string   `json:"framework"`
	Model         string   `json:"model"`
	MaxIters      int      `json:"maxIters"`
	Capabilities  []string `json:"capabilities"`
	ToolProvider  string   `json:"toolProvider"`
	MCPConfigured bool     `json:"mcpConfigured"`
}

// AgentMetaPayload 对应 SSE meta 事件载荷。
type AgentMetaPayload struct {
	ConversationID string `json:"conversationId"`
	TaskID         string `json:"taskId"`
}

// AgentMessageDelta 对应 SSE message 事件载荷（type: answer | reasoning | error）。
type AgentMessageDelta struct {
	Type  string `json:"type"`
	Delta string `json:"delta"`
}

// AgentBlockPayload 对应 SSE block 事件载荷（工具进度或文本封口）。
type AgentBlockPayload struct {
	Kind           string `json:"kind"`
	At             string `json:"at,omitempty"`
	Name           string `json:"name,omitempty"`
	DisplayName    string `json:"displayName,omitempty"`
	Status         string `json:"status,omitempty"`
	Result         string `json:"result,omitempty"`
	OK             *bool  `json:"ok,omitempty"`
	ToolCallID     string `json:"toolCallId,omitempty"`
	StartedAt      *int64 `json:"startedAt,omitempty"`
	EndedAt        *int64 `json:"endedAt,omitempty"`
	DurationMs     *int64 `json:"durationMs,omitempty"`
	DurationSource string `json:"durationSource,omitempty"`
}

// AgentFinishPayload 对应 SSE finish 事件载荷。
type AgentFinishPayload struct {
	MessageID     string `json:"messageId,omitempty"`
	Title         string `json:"title,omitempty"`
	MessageStatus string `json:"messageStatus"`
	DurationMs    int64  `json:"durationMs"`
}

// AgentCancelPayload 对应 SSE cancel 事件载荷。
type AgentCancelPayload struct {
	MessageStatus string `json:"messageStatus"`
	DurationMs    int64  `json:"durationMs"`
}
