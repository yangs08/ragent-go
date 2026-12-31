package system

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"ragent-go/internal/define"
	"ragent-go/internal/pkg/ctxx"
	"ragent-go/internal/pkg/httpx"
)

// Handler 负责系统认证路由（/auth/login、/auth/logout、/user/me）与登录态中间件。
type Handler struct {
	auth       *AuthService
	limiter    *LoginLimiter
	reqTimeout time.Duration
	logger     *slog.Logger
}

func NewHandler(auth *AuthService, limiter *LoginLimiter, reqTimeout time.Duration, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{
		auth:       auth,
		limiter:    limiter,
		reqTimeout: reqTimeout,
		logger:     logger,
	}
}

// RegisterRoutes 将认证路由挂载到指定路由组（已自带普通接口 RequestTimeout）。
func (h *Handler) RegisterRoutes(rg *gin.RouterGroup) {
	rg.POST("/auth/login", h.loginLimitMiddleware(), h.Login)
	protected := rg.Group("", h.RequireLogin())
	{
		protected.GET("/user/me", h.Me)
		protected.POST("/auth/logout", h.Logout)
	}
}

// RequireLogin 校验 Authorization 原始 token 并把可信 User 注入请求 context。
// 数据库认证查询单独使用 reqTimeout 限制，不截断后续 SSE 长连接生命周期。
func (h *Handler) RequireLogin() gin.HandlerFunc {
	return func(c *gin.Context) {
		values := c.Request.Header.Values("Authorization")
		if len(values) != 1 {
			httpx.Fail(c, h.logger, define.ClientError("未登录或登录已过期"))
			return
		}
		authCtx := c.Request.Context()
		var cancel context.CancelFunc
		if h.reqTimeout > 0 {
			authCtx, cancel = context.WithTimeout(authCtx, h.reqTimeout)
		}
		user, err := h.auth.Authenticate(authCtx, values[0])
		if cancel != nil {
			cancel()
		}
		if err != nil {
			httpx.Fail(c, h.logger, err)
			return
		}
		c.Request = c.Request.WithContext(ctxx.WithUser(c.Request.Context(), user))
		c.Next()
	}
}

func (h *Handler) loginLimitMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if h.limiter != nil && !h.limiter.Allow(c.ClientIP()) {
			httpx.Fail(c, h.logger, define.ClientError("登录尝试过于频繁，请稍后重试"))
			return
		}
		c.Next()
	}
}

func (h *Handler) Login(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var req define.LoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Fail(c, h.logger, define.ClientError("请求参数不合法"))
		return
	}
	if !define.UsernamePattern.MatchString(req.Username) {
		httpx.Fail(c, h.logger, define.ClientError("用户名或密码错误"))
		return
	}
	res, err := h.auth.Login(c.Request.Context(), req)
	if err != nil {
		httpx.Fail(c, h.logger, err)
		return
	}
	httpx.OK(c, res)
}

func (h *Handler) Me(c *gin.Context) {
	user, err := ctxx.RequireUser(c.Request.Context())
	if err != nil {
		httpx.Fail(c, h.logger, err)
		return
	}
	httpx.OK(c, user)
}

func (h *Handler) Logout(c *gin.Context) {
	if err := h.auth.Logout(c.Request.Context(), c.GetHeader("Authorization")); err != nil {
		httpx.Fail(c, h.logger, err)
		return
	}
	httpx.OK(c, nil)
}
