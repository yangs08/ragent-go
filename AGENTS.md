# 项目协作约定

- 修改代码和文档后，等待用户明确确认才可 `git commit` 或 `git push`；不自动提交或推送。
- 架构以 `docs/ARCHITECTURE.md` 为准：面向完整 Ragent 演进的 Go 模块化单体（显式依赖注入、按业务域垂直分包、零全局可变状态）。
- 配置按模块拆分在 `configs/*.yaml`（`server` / `database` / `auth` / `ai` / `rag` / `agent`），密钥只走 `.env` 或系统环境变量；装载在 `internal/config/loader.go` 显式完成，不使用反射隐式拼路径。
- 跨模块共享契约与 DTO 按模块放在 `internal/define/*.go`（`common` / `config` / `system` / `ai` / `rag` / `agent`），纯数据定义、零外部资源初始化；数据库表模型紧贴各自业务域的 `repo.go`。
- 所有服务、仓储、限流器、模型路由器、Handler 必须通过构造函数（`NewXxx`）显式注入依赖，由 `internal/app/app.go` 集中装配与释放；禁止引入全局可变 `DB`/`Config`/`Service` 单例。
- 每个业务域（`internal/system`、`internal/rag`、`internal/agent`）保持统一职责边界：`repo.go`（数据库访问）→ `service.go`（纯 Go 业务，仅接收 `context.Context`，不碰 `*gin.Context`）→ `handler.go`（HTTP/SSE 参数校验、路由注册与响应输出）。
- 普通接口通过 `internal/pkg/httpx` 输出统一 `define.Result`（HTTP 200 + `code`），并受 `httpx.RequestTimeout` 约束；SSE 流式接口使用 `httpx.SSEWriter`（独立受 `Agent.Timeout` 与单帧写出期限保护，已提交响应不追加 JSON，`done` 帧为原始 `[DONE]`）。
- 日志统一用 `httpx.FailureAttrs` 提取安全诊断字段，绝不输出密码、token、SQL、查询问题原文或模型供应商原始响应正文。
- 保持 `github.com/cloudwego/eino v0.9.22`；模型接入与容错（三态熔断、候选降级、流式首包超时探测）统一放在 `internal/infra/ai`，直接实现 Eino `model.ToolCallingChatModel`。
- 唯一服务端入口为 `cmd/server`（通过 `-migrate` 执行迁移、`-create-user` 创建账号）；不新增零散实验性 `cmd/*check` 二进制。
- 测试聚焦身份隔离、取消、SSE 协议、预算、熔断降级、并发占用与关键失败路径；改动后必须运行 `go vet ./...`、`go test -race ./...` 和 `go build ./cmd/...`。
- 新代码遵循 `gofmt`，复杂设计原因与失败边界用中文注释说明。
