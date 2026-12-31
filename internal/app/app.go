package app

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/gin-gonic/gin"

	"ragent-go/internal/agent"
	"ragent-go/internal/agent/engine"
	agenttool "ragent-go/internal/agent/tool"
	"ragent-go/internal/define"
	"ragent-go/internal/infra/ai"
	"ragent-go/internal/infra/db"
	"ragent-go/internal/pkg/httpx"
	"ragent-go/internal/rag"
	"ragent-go/internal/system"
)

// App 是服务端显式依赖注入装配根，持有配置、日志、连接池、业务服务与 HTTP 路由，彻底消除全局变量。
type App struct {
	cfg          define.Config
	logger       *slog.Logger
	tx           *db.TxManager
	router       *gin.Engine
	authSvc      *system.AuthService
	agentEnabled bool
}

// New 按显式依赖顺序装配服务端全部组件；调用方退出时必须调用 Close 释放底层资源。
func New(ctx context.Context, cfg define.Config) (*App, error) {
	httpx.RegisterValidators()
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.Server.LogLevel}))
	slog.SetDefault(logger)

	application := &App{
		cfg:    cfg,
		logger: logger,
	}

	r := gin.New()
	r.HandleMethodNotAllowed = true
	r.RedirectTrailingSlash = false
	_ = r.SetTrustedProxies(nil)
	// 普通接口的 RequestTimeout 在分组中挂载，确保长连接 SSE 路由不受 5s 短超时误杀。
	r.Use(httpx.RequestLog(logger), httpx.Recovery(logger))

	root := r.Group(cfg.Server.BasePath)
	standard := root.Group("", httpx.RequestTimeout(cfg.Server.RequestTimeout))
	{
		standard.GET("/healthz", func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusOK, gin.H{"status": "ok"})
		})
		standard.HEAD("/healthz", func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			c.Status(http.StatusOK)
		})
	}

	if cfg.Database.Enabled {
		gormDB, err := db.Open(ctx, cfg.Database)
		if err != nil {
			return nil, err
		}
		application.tx = db.NewTxManager(gormDB)
		logger.Info("database connected")

		sysRepo := system.NewRepository(application.tx)
		authSvc := system.NewAuthService(sysRepo, cfg.Auth, logger)
		initCtx, cancel := context.WithTimeout(ctx, cfg.Database.ConnectTimeout)
		err = authSvc.Init(initCtx)
		cancel()
		if err != nil {
			_ = application.Close()
			return nil, err
		}
		application.authSvc = authSvc

		sysHandler := system.NewHandler(authSvc, system.NewLoginLimiter(cfg.Auth), cfg.Server.RequestTimeout, logger)
		sysHandler.RegisterRoutes(standard)

		chatSvc, err := buildAgentChatService(ctx, cfg, logger)
		if err != nil {
			_ = application.Close()
			return nil, err
		}
		if chatSvc != nil {
			application.agentEnabled = true
			agentHandler := agent.NewHandler(chatSvc, logger)
			authedStandard := standard.Group("", sysHandler.RequireLogin())
			authedStream := root.Group("", sysHandler.RequireLogin())
			agentHandler.RegisterRoutes(authedStandard, authedStream)
		}
	}

	application.router = r
	return application, nil
}

// Run 监听 HTTP 地址并在 ctx 取消时执行优雅停机。
func (a *App) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", a.cfg.Server.HTTPAddr)
	if err != nil {
		return err
	}
	a.logger.Info("server started",
		"address", listener.Addr().String(),
		"base_path", a.cfg.Server.BasePath,
		"db_enabled", a.tx != nil,
		"agent_enabled", a.agentEnabled,
	)
	err = httpx.Serve(ctx, listener, a.router, a.cfg.Server.ShutdownTimeout)
	if err == nil {
		a.logger.Info("server stopped gracefully")
	}
	return err
}

// Router 返回装配好的 Gin 引擎（便于测试）。
func (a *App) Router() *gin.Engine { return a.router }

// Close 释放数据库连接池等基础设施资源。
func (a *App) Close() error {
	if a.tx != nil {
		return a.tx.Close()
	}
	return nil
}

func buildAgentChatService(ctx context.Context, cfg define.Config, logger *slog.Logger) (*agent.ChatService, error) {
	if strings.TrimSpace(cfg.AI.BaseURL) == "" || strings.TrimSpace(cfg.AI.Model) == "" {
		logger.Info("agent routes disabled: ai base_url or model name not configured")
		return nil, nil
	}
	chatModel, err := ai.NewChatModel(ctx, cfg.AI, ai.NewHealthStore(ai.HealthConfig{}))
	if err != nil {
		return nil, err
	}
	orderTool, err := agenttool.NewOrderTool(agenttool.DemoOrders())
	if err != nil {
		return nil, err
	}
	knowledgeTool, err := agenttool.NewKnowledgeTool(rag.NewDemoRetriever())
	if err != nil {
		return nil, err
	}
	assistant, err := engine.New(chatModel, []einotool.InvokableTool{orderTool, knowledgeTool}, agent.DefaultDefinition(), cfg.Agent)
	if err != nil {
		return nil, err
	}
	meta := define.AgentEngineMeta{
		Framework:     "Eino",
		Model:         cfg.AI.Model,
		MaxIters:      cfg.Agent.MaxIterations,
		Capabilities:  []string{"streaming", "multi_turn", "tools", "stop"},
		ToolProvider:  "local_demo",
		MCPConfigured: false,
	}
	return agent.NewChatService(assistant, meta)
}
