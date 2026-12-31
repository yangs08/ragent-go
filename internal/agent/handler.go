package agent

import (
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"ragent-go/internal/define"
	"ragent-go/internal/pkg/httpx"
)

const sseWriteTimeout = 10 * time.Second

// Handler 负责 /agent/v1/* 的 HTTP 参数校验、SSE 推流与路由注册。
type Handler struct {
	chat   *ChatService
	logger *slog.Logger
}

func NewHandler(chat *ChatService, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{chat: chat, logger: logger}
}

// RegisterRoutes 将 Agent 普通接口挂在带短超时的 standard 组，SSE 聊天接口挂在无短超时的 stream 组。
func (h *Handler) RegisterRoutes(standard, stream *gin.RouterGroup) {
	standard.GET("/agent/v1/meta", h.Meta)
	standard.POST("/agent/v1/stop", h.Stop)
	stream.GET("/agent/v1/chat", h.Chat)
}

func (h *Handler) Meta(c *gin.Context) {
	httpx.OK(c, h.chat.Meta())
}

func (h *Handler) Stop(c *gin.Context) {
	var query define.AgentStopQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		httpx.Fail(c, h.logger, define.ClientError("请求参数不合法"))
		return
	}
	if err := h.chat.Stop(c.Request.Context(), query.TaskID); err != nil {
		httpx.Fail(c, h.logger, err)
		return
	}
	httpx.OK(c, nil)
}

func (h *Handler) Chat(c *gin.Context) {
	var query define.AgentChatQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		httpx.Fail(c, h.logger, define.ClientError("请求参数不合法"))
		return
	}
	question := strings.TrimSpace(query.Question)
	if utf8.RuneCountInString(question) > define.MaxAgentQuestionRunes {
		httpx.Fail(c, h.logger, define.ClientError("请求参数不合法"))
		return
	}

	run, err := h.chat.Prepare(c.Request.Context(), question, query.ConversationID)
	if err != nil {
		httpx.Fail(c, h.logger, err)
		return
	}

	sse, err := httpx.NewSSEWriter(c.Writer, sseWriteTimeout)
	if err != nil {
		run.Release()
		httpx.Fail(c, h.logger, define.ServerError("系统暂不可用", "start sse stream", err))
		return
	}
	defer sse.Close()

	err = run.Execute(func(frame SSEFrame) error {
		if frame.RawData != "" {
			return sse.SendRaw(frame.Event, frame.RawData)
		}
		return sse.SendJSON(frame.Event, frame.Data)
	})
	if err != nil {
		attrs := httpx.FailureAttrs("agent sse chat", err)
		attrs = append(attrs,
			"request_id", c.Writer.Header().Get("X-Request-ID"),
			"conversation_id", run.ConversationID,
			"task_id", run.TaskID,
		)
		h.logger.ErrorContext(c.Request.Context(), "agent chat failed", attrs...)
	}
}
