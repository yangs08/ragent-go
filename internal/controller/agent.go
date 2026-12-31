package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"ragent-go/internal/bootstrap"
	"ragent-go/internal/common"
	"ragent-go/internal/define"
	"ragent-go/internal/service"
)

// sseWriteTimeout 约束单帧 SSE 写出时间，避免慢消费者或半开连接长期阻塞同步回调。
const sseWriteTimeout = 10 * time.Second

// AgentController 负责 /agent/v1/* 的 HTTP 参数校验、SSE 协议编码与停止/元信息输出。
type AgentController struct {
	chat *service.AgentChatService
}

// NewAgentController 绑定有实例依赖的 AgentChatService。
func NewAgentController(chat *service.AgentChatService) *AgentController {
	return &AgentController{chat: chat}
}

// Meta 返回当前服务实际启用的 Eino 引擎与能力清单。
func (a *AgentController) Meta(c *gin.Context) {
	common.OutputSuccess(c, a.chat.Meta())
}

// Stop 按当前登录用户属主校验并取消指定 taskId 的在途流式任务。
func (a *AgentController) Stop(c *gin.Context) {
	var query define.AgentStopQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		common.OutputError(c, define.ClientError("请求参数不合法"))
		return
	}
	if err := a.chat.Stop(c.Request.Context(), query.TaskID); err != nil {
		common.OutputError(c, err)
		return
	}
	common.OutputSuccess(c, nil)
}

// Chat 建立 SSE 连接并流式输出 Agent 执行轨迹。
// 建流前错误通过 common.OutputError 返回 JSON Result；建流后严禁追加 JSON。
func (a *AgentController) Chat(c *gin.Context) {
	var query define.AgentChatQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		common.OutputError(c, define.ClientError("请求参数不合法"))
		return
	}
	question := strings.TrimSpace(query.Question)
	if utf8.RuneCountInString(question) > define.MaxAgentQuestionRunes {
		common.OutputError(c, define.ClientError("请求参数不合法"))
		return
	}

	run, err := a.chat.Prepare(c.Request.Context(), question, query.ConversationID)
	if err != nil {
		common.OutputError(c, err)
		return
	}

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		run.Release()
		common.OutputError(c, define.ServerError("系统暂不可用", "start sse stream", errors.New("response writer does not support flushing")))
		return
	}

	// 建流前已通过全部业务校验，此处提交 SSE 响应头后不再输出 JSON Result。
	headers := c.Writer.Header()
	headers.Set("Content-Type", "text/event-stream; charset=utf-8")
	headers.Set("Cache-Control", "no-cache, no-store")
	headers.Set("Connection", "keep-alive")
	headers.Set("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	flusher.Flush()

	rc := http.NewResponseController(c.Writer)
	emit := func(frame service.SSEFrame) error {
		var payload string
		if frame.RawData != "" {
			payload = frame.RawData
		} else {
			raw, marshalErr := json.Marshal(frame.Data)
			if marshalErr != nil {
				return marshalErr
			}
			payload = string(raw)
		}
		// 设置单帧写出期限；底层测试替身（如 httptest.ResponseRecorder）不支持时安全忽略。
		if dlErr := rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout)); dlErr != nil && !errors.Is(dlErr, errors.ErrUnsupported) {
			return dlErr
		}
		if _, writeErr := fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", frame.Event, payload); writeErr != nil {
			return writeErr
		}
		flusher.Flush()
		return nil
	}

	if err := run.Execute(emit); err != nil {
		attrs := common.FailureAttrs("agent sse chat", err)
		attrs = append(attrs,
			"request_id", c.Writer.Header().Get("X-Request-ID"),
			"conversation_id", run.ConversationID,
			"task_id", run.TaskID,
		)
		bootstrap.Logger.ErrorContext(c.Request.Context(), "agent chat failed", attrs...)
	}
}
