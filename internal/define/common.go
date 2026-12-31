package define

// 统一业务状态码，对齐 Ragent 契约。
const (
	CodeSuccess     = "0"
	CodeClientError = "A000001"
	CodeServerError = "B000001"
)

// Result 是普通业务 HTTP 接口的统一返回信封；SSE 流接口不套此结构。
type Result struct {
	Code      string `json:"code"`
	Message   string `json:"message,omitempty"`
	Data      any    `json:"data"`
	RequestID string `json:"requestId,omitempty"`
}

// BusinessError 在业务层与输出层之间传递错误分类、安全提示和内部原因。
// Error() 仅返回安全提示，Cause 保留给日志与 errors.Is/As，绝不直接暴露给客户端。
type BusinessError struct {
	Code      string
	Message   string
	Operation string `json:"-"`
	Cause     error  `json:"-"`
}

func (e *BusinessError) Error() string { return e.Message }

func (e *BusinessError) Unwrap() error { return e.Cause }

// ClientError 表示参数不合法、未登录、无权访问等可预期客户端失败。
func ClientError(message string) error {
	return &BusinessError{Code: CodeClientError, Message: message}
}

// ServerError 表示数据库、模型服务等内部失败，同时保留脱敏提示和内部诊断原因。
func ServerError(message, operation string, cause error) error {
	return &BusinessError{Code: CodeServerError, Message: message, Operation: operation, Cause: cause}
}
