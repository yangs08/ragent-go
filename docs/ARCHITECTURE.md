# ragent-go 架构与封装规范

本项目以 [nageoffer/ragent](https://github.com/nageoffer/ragent) 为蓝图，采用 **Go + CloudWeGo Eino (`v0.9.22`)** 构建面向完整 Agentic RAG 演进的**模块化单体服务端**，在实现完整系统的过程中逐模块深入掌握 RAG 与 Agent 机制。

---

## 1. 目录结构与依赖方向

```text
ragent-go/
├── cmd/server/                 # 唯一主入口（支持 serve / -migrate / -create-user）
├── configs/                    # 按业务域拆分的 YAML 配置（server/database/auth/ai/rag/agent）
├── migrations/                 # goose 版本化 SQL 迁移
└── internal/
    ├── define/                 # 纯契约层（common/config/system/ai/rag/agent），零外部依赖
    ├── config/                 # 显式模块配置装载与启动一致性校验
    ├── pkg/
    │   ├── ctxx/               # 可信 UserContext 与数据库事务 TxContext
    │   └── httpx/              # 统一 Result、SSEWriter、中间件、脱敏日志与优雅停机
    ├── infra/
    │   ├── db/                 # PostgreSQL (GORM) 连接（远程强制 verify-full）、goose 迁移与 TxManager
    │   └── ai/                 # Eino OpenAI 模型客户端、三态熔断器、候选降级与流式首包探测
    ├── system/                 # 系统域：账号、会话认证、IP 令牌桶限流（repo / service / rate_limit / handler）
    ├── rag/                    # RAG 域：混合检索通道、后处理链与 v1 Eino Compose Workflow（演进中）
    ├── agent/                  # Agent 域：v2 Eino ADK ReAct 引擎、工具、会话编排与 SSE Handler
    │   ├── engine/             # Eino ADK Runner、消息配对校验与单轮工具预算
    │   └── tool/               # Eino Tool 适配（当前含演示订单/知识工具，后续接真实 RAG 与 MCP）
    └── app/                    # 显式依赖注入装配根（组装所有资源与路由，零全局变量）
```

**单向依赖规则**：
`define` → `pkg` / `config` → `infra` → 业务域（`system` / `rag` / `agent`）→ `app` → `cmd/server`。下层绝不反向导入上层；业务域之间仅通过最小接口与 `define` 契约协作。

---

## 2. 域内统一封装模式

所有业务域保持一致的职责切分：

| 层次 | 职责 | 约束 |
| :--- | :--- | :--- |
| **`define/<domain>.go`** | 跨模块 DTO、枚举、错误码、SSE 载荷、配置结构 | 纯数据结构，不初始化外部资源 |
| **`repo.go`** | 持有 `*db.TxManager`，定义 GORM 表结构与 SQL 查询 | 禁止依赖全局变量，事务通过 `ctxx.WithTx` 透传 |
| **`service.go`** | 组织核心业务流程、权限与身份归属校验 | 仅接收 `context.Context`，禁止导入 `gin` |
| **`handler.go`** | HTTP/SSE 绑定校验、调用 Service、输出响应、暴露 `RegisterRoutes` | 不直连数据库；普通接口走 `httpx.OK`/`Fail`，SSE 走 `httpx.SSEWriter` |

---

## 3. 核心工程约束

1. **零全局可变状态**：取消旧版 `bootstrap.DB/Config` 全局变量与伪单例；全部依赖通过构造函数显式注入并在 `internal/app/app.go` 集中管理生命周期。
2. **HTTP 与 SSE 超时分离**：普通接口挂载 `httpx.RequestTimeout`（默认 5s）；SSE 长流路由（`GET /agent/v1/chat`）独立由 `Agent.Timeout` 与 `SSEWriter` 单帧写出期限（10s）保护，登录查库阶段仍在 `RequireLogin` 内受 `RequestTimeout` 限制。
3. **建流前与建流后边界**：SSE 路由在调用 `httpx.NewSSEWriter` 之前完成入参校验、会话归属检查与并发占用加锁，失败返回标准 JSON `define.Result`；建流后严禁再追加 JSON，`done` 帧输出原始 `[DONE]`。
4. **路由前缀可配置**：`configs/server.yaml` 默认 `base_path: ""`（无前缀），需要对接原 Ragent React 前端时可配置为 `/api/ragent`。
5. **模型容错直连 Eino**：`internal/infra/ai.RoutingChatModel` 实现 Eino `model.ToolCallingChatModel`，内置三态熔断、候选降级、流式首包超时探测，用户取消不计失败、内容审核拒收不触发熔断。
