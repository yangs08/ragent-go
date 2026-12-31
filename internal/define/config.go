package define

import (
	"log/slog"
	"time"
)

// Config 汇总各业务模块配置；每个顶层字段对应 configs/<module>.yaml。
// 优先级：系统环境变量 > .env > YAML > envDefault；敏感字段使用 yaml:"-" 禁止落盘 YAML。
type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Database DatabaseConfig `yaml:"database"`
	Auth     AuthConfig     `yaml:"auth"`
	AI       AIConfig       `yaml:"ai"`
	RAG      RAGConfig      `yaml:"rag"`
	Agent    AgentConfig    `yaml:"agent"`
}

// ServerConfig 控制 HTTP 监听、路由前缀、普通接口超时与日志级别。
type ServerConfig struct {
	HTTPAddr        string        `yaml:"http_addr" env:"RAGENT_HTTP_ADDR" envDefault:"127.0.0.1:8080"`
	BasePath        string        `yaml:"base_path" env:"RAGENT_BASE_PATH" envDefault:""`
	RequestTimeout  time.Duration `yaml:"request_timeout" env:"RAGENT_REQUEST_TIMEOUT" envDefault:"5s"`
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout" env:"RAGENT_SHUTDOWN_TIMEOUT" envDefault:"5s"`
	LogLevel        slog.Level    `yaml:"log_level" env:"RAGENT_LOG_LEVEL" envDefault:"INFO"`
}

// DatabaseConfig 控制 PostgreSQL 连接池与 TLS 安全策略。
type DatabaseConfig struct {
	Enabled         bool          `yaml:"enabled" env:"RAGENT_DB_ENABLED" envDefault:"false"`
	Host            string        `yaml:"host" env:"RAGENT_DB_HOST" envDefault:"127.0.0.1"`
	Port            int           `yaml:"port" env:"RAGENT_DB_PORT" envDefault:"15432"`
	Name            string        `yaml:"name" env:"RAGENT_DB_NAME" envDefault:"ragent_go"`
	User            string        `yaml:"user" env:"RAGENT_DB_USER" envDefault:"ragent"`
	Password        string        `yaml:"-" env:"RAGENT_DB_PASSWORD"`
	SSLMode         string        `yaml:"sslmode" env:"RAGENT_DB_SSLMODE" envDefault:"disable"`
	MaxOpenConns    int           `yaml:"max_open_conns" env:"RAGENT_DB_MAX_OPEN_CONNS" envDefault:"10"`
	MaxIdleConns    int           `yaml:"max_idle_conns" env:"RAGENT_DB_MAX_IDLE_CONNS" envDefault:"5"`
	ConnectTimeout  time.Duration `yaml:"connect_timeout" env:"RAGENT_DB_CONNECT_TIMEOUT" envDefault:"5s"`
	ConnMaxLifetime time.Duration `yaml:"conn_max_lifetime" env:"RAGENT_DB_CONN_MAX_LIFETIME" envDefault:"30m"`
	ConnMaxIdleTime time.Duration `yaml:"conn_max_idle_time" env:"RAGENT_DB_CONN_MAX_IDLE_TIME" envDefault:"5m"`
}

// AuthConfig 控制登录会话有效期和按客户端 IP 生效的登录限流。
type AuthConfig struct {
	SessionTTL    time.Duration `yaml:"session_ttl" env:"RAGENT_AUTH_SESSION_TTL" envDefault:"24h"`
	LoginWindow   time.Duration `yaml:"login_window" env:"RAGENT_AUTH_LOGIN_WINDOW" envDefault:"1m"`
	LoginAttempts int           `yaml:"login_attempts" env:"RAGENT_AUTH_LOGIN_ATTEMPTS" envDefault:"10"`
}

// AIConfig 配置 OpenAI 兼容模型客户端及流式首包超时参数（后续可扩展多候选 Tier 路由）。
type AIConfig struct {
	BaseURL             string        `yaml:"base_url" env:"RAGENT_MODEL_BASE_URL"`
	Model               string        `yaml:"name" env:"RAGENT_MODEL_NAME"`
	APIKey              string        `yaml:"-" env:"RAGENT_MODEL_API_KEY"`
	Timeout             time.Duration `yaml:"timeout" env:"RAGENT_MODEL_TIMEOUT" envDefault:"20s"`
	MaxCompletionTokens int           `yaml:"max_completion_tokens" env:"RAGENT_MODEL_MAX_COMPLETION_TOKENS" envDefault:"512"`
	FirstTokenTimeout   time.Duration `yaml:"first_token_timeout" env:"RAGENT_MODEL_FIRST_TOKEN_TIMEOUT" envDefault:"15s"`
}

// RAGConfig 配置知识检索通道、预算与融合精排参数。
type RAGConfig struct {
	VectorType           string        `yaml:"vector_type" env:"RAGENT_RAG_VECTOR_TYPE" envDefault:"pg"`
	DefaultTopK          int           `yaml:"default_top_k" env:"RAGENT_RAG_DEFAULT_TOP_K" envDefault:"10"`
	RecallBudget         int           `yaml:"recall_budget" env:"RAGENT_RAG_RECALL_BUDGET" envDefault:"20"`
	RRFK                 int           `yaml:"rrf_k" env:"RAGENT_RAG_RRF_K" envDefault:"20"`
	RerankCandidateLimit int           `yaml:"rerank_candidate_limit" env:"RAGENT_RAG_RERANK_CANDIDATE_LIMIT" envDefault:"40"`
	MinRerankScore       float64       `yaml:"min_rerank_score" env:"RAGENT_RAG_MIN_RERANK_SCORE" envDefault:"0.2"`
	ChannelTimeout       time.Duration `yaml:"channel_timeout" env:"RAGENT_RAG_CHANNEL_TIMEOUT" envDefault:"15s"`
}

// AgentConfig 限制单轮 Agent 执行的迭代次数、工具调用预算与总时限。
type AgentConfig struct {
	MaxIterations int           `yaml:"max_iterations" env:"RAGENT_AGENT_MAX_ITERATIONS" envDefault:"4"`
	MaxToolCalls  int           `yaml:"max_tool_calls" env:"RAGENT_AGENT_MAX_TOOL_CALLS" envDefault:"3"`
	Timeout       time.Duration `yaml:"timeout" env:"RAGENT_AGENT_TIMEOUT" envDefault:"30s"`
}
