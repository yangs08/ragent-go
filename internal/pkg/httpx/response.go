package httpx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"ragent-go/internal/define"
)

// FailureAttrs 将错误转为安全 slog 字段，绝不打印原始 err.Error() 以防泄露 SQL/凭据/供应商正文。
func FailureAttrs(operation string, err error) []any {
	var business *define.BusinessError
	if errors.As(err, &business) && business.Cause != nil {
		err = business.Cause
	}
	attrs := []any{"operation", operation, "error_type", fmt.Sprintf("%T", err)}
	var sqlErr interface{ SQLState() string }
	if errors.As(err, &sqlErr) {
		attrs = append(attrs, "sqlstate", sqlErr.SQLState())
	}
	if errors.Is(err, context.Canceled) {
		attrs = append(attrs, "reason", "canceled")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		attrs = append(attrs, "reason", "deadline_exceeded")
	}
	return attrs
}

// OK 输出标准业务成功信封。
func OK(c *gin.Context, data any) {
	writeResult(c, define.CodeSuccess, "", data)
}

// Fail 将业务或系统错误映射为统一 HTTP 200 JSON 业务信封；已提交的响应不会重复追加。
func Fail(c *gin.Context, logger *slog.Logger, err error) {
	code, message := define.CodeServerError, "系统暂不可用"
	var business *define.BusinessError
	if errors.As(err, &business) {
		code, message = business.Code, business.Message
	}
	if code == define.CodeServerError && logger != nil {
		op := "http request"
		if business != nil && business.Operation != "" {
			op = business.Operation
		}
		attrs := FailureAttrs(op, err)
		attrs = append(attrs, "request_id", c.Writer.Header().Get("X-Request-ID"))
		logger.ErrorContext(c.Request.Context(), "request failed", attrs...)
	}
	c.Abort()
	writeResult(c, code, message, nil)
}

func writeResult(c *gin.Context, code, message string, data any) {
	if c.Writer.Written() {
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, define.Result{
		Code:      code,
		Message:   message,
		Data:      data,
		RequestID: c.Writer.Header().Get("X-Request-ID"),
	})
}
