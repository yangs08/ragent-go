package define

import "errors"

// AI 基础设施层哨兵错误，供模型路由、降级与日志分类识别。
var (
	ErrModelProvider      = errors.New("model provider request failed")
	ErrEmptyModelResponse = errors.New("model returned no text")
	ErrFirstTokenTimeout  = errors.New("model first-token timeout")
	ErrContentRejected    = errors.New("model content rejected")
)

// ModelTarget 描述一个候选模型目标（供多供应商 Tier 路由与熔断使用）。
type ModelTarget struct {
	ID       string
	Provider string
	Model    string
	Priority int
}
