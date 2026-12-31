# ragent-go

以 [nageoffer/ragent](https://github.com/nageoffer/ragent) 为蓝图的 **Go + CloudWeGo Eino (`v0.9.22`)** Agentic RAG 服务端，采用显式依赖注入、按业务域垂直分包的 Go 模块化单体架构，在构建完整企业级 RAG / Agent 平台的过程中深入实践 Eino 与 Agent 工程机制。

## 目录概览

- `cmd/server`：唯一主入口（支持启动 HTTP 服务、`-migrate` 执行数据库迁移、`-create-user` 创建账号）
- `configs/`：按模块拆分的 YAML 配置（`server` / `database` / `auth` / `ai` / `rag` / `agent`），敏感凭据仅走 `.env` 或环境变量
- `migrations/`：PostgreSQL 版本化 SQL 迁移（`goose`）
- `internal/define/`：按模块拆分的纯契约与 DTO 层
- `internal/config/`：显式模块配置加载与启动校验
- `internal/pkg/`：`ctxx`（用户/事务上下文）与 `httpx`（统一 `Result`、`SSEWriter`、中间件、脱敏日志、优雅停机）
- `internal/infra/`：`db`（PostgreSQL + `TxManager`）与 `ai`（Eino OpenAI 客户端、三态熔断、候选降级、流式首包超时探测）
- `internal/system/`：账号、会话认证与 IP 令牌桶登录限流
- `internal/rag/`：混合检索接口与后续知识摄取 / Workflow 域
- `internal/agent/`：Eino ADK ReAct 引擎（`engine/`）、工具（`tool/`）、流式聊天编排与 HTTP SSE 路由（`chat_service.go`、`handler.go`）
- `internal/app/`：显式依赖注入装配根

## 常用命令

```bash
# 运行静态检查
make vet

# 运行全量竞态单元测试
make test

# 编译服务端二进制
make build

# 启动服务（默认监听 127.0.0.1:8080，默认无路由前缀，可在 configs/server.yaml 配置 base_path）
make run

# 执行 PostgreSQL 迁移（需先开启 RAGENT_DB_ENABLED=true）
make migrate
```

详细架构与学习路线见 [`docs/ARCHITECTURE.md`](./docs/ARCHITECTURE.md)、[`docs/ROADMAP.md`](./docs/ROADMAP.md) 与 [`docs/api/agent.openapi.json`](./docs/api/agent.openapi.json)。
