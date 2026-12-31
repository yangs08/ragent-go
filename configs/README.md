# 配置说明

`configs/` 按业务域拆分为 6 个可提交的 YAML 文件，敏感凭据（`RAGENT_DB_PASSWORD`、`RAGENT_MODEL_API_KEY`、`RAGENT_INIT_PASSWORD`）严禁写入 YAML，仅通过 `.env` 或系统环境变量注入。

```text
configs/
├── server.yaml     # HTTP 监听地址、可选 base_path、普通接口超时、优雅停机、日志级别
├── database.yaml   # PostgreSQL 连接池与 TLS 策略（非回环地址强制 verify-full）
├── auth.yaml       # 会话有效期（数据库时钟）与按 IP 令牌桶登录限流
├── ai.yaml         # OpenAI 兼容模型地址、模型名、超时与流式首包超时
├── rag.yaml        # 向量存储类型、多通道检索预算、RRF 与精排闸门
└── agent.yaml      # Agent 最大迭代轮数、单轮工具预算与执行总时限
```

## 加载优先级与代码位置

- 结构体定义：[`internal/define/config.go`](../internal/define/config.go)
- 显式加载器：[`internal/config/loader.go`](../internal/config/loader.go)
- 优先级：**默认值（`envDefault`） < 模块 YAML < `.env` < 系统环境变量（`RAGENT_*`）**

## 本地 PostgreSQL（pgvector）

```bash
RAGENT_DB_PASSWORD=your-dev-pass make db-up
RAGENT_DB_ENABLED=true RAGENT_DB_PASSWORD=your-dev-pass make migrate
```
