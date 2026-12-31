package httpx

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"

	"ragent-go/internal/define"
)

var validatorOnce sync.Once

// RegisterValidators 注册项目通用参数校验标签（按字节计数的 minbytes/maxbytes 与非空白 notblank）。
func RegisterValidators() {
	validatorOnce.Do(func() {
		v, ok := binding.Validator.Engine().(*validator.Validate)
		if !ok {
			return
		}
		_ = v.RegisterValidation("minbytes", func(fl validator.FieldLevel) bool {
			n, err := strconv.Atoi(fl.Param())
			return err == nil && len(fl.Field().String()) >= n
		})
		_ = v.RegisterValidation("maxbytes", func(fl validator.FieldLevel) bool {
			n, err := strconv.Atoi(fl.Param())
			return err == nil && len(fl.Field().String()) <= n
		})
		_ = v.RegisterValidation("notblank", func(fl validator.FieldLevel) bool {
			return strings.TrimSpace(fl.Field().String()) != ""
		})
	})
}

// RequestLog 注入 X-Request-ID 并记录安全访问日志（仅记录 Path，不记录可能含用户提问的 RawQuery）。
func RequestLog(logger *slog.Logger) gin.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(c *gin.Context) {
		started := time.Now()
		requestID := rand.Text()
		c.Header("X-Request-ID", requestID)
		c.Next()
		logger.InfoContext(c.Request.Context(), "http request completed",
			"request_id", requestID,
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", c.Writer.Status(),
			"duration_ms", time.Since(started).Milliseconds(),
		)
	}
}

// Recovery 捕获未处理 panic；若响应尚未提交则返回 HTTP 500 脱敏错误，已提交连接不再追加 JSON。
func Recovery(logger *slog.Logger) gin.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(c *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				requestID := c.Writer.Header().Get("X-Request-ID")
				logger.ErrorContext(c.Request.Context(), "http panic recovered",
					"request_id", requestID,
					"panic_type", fmt.Sprintf("%T", rec),
					"path", c.Request.URL.Path,
				)
				c.Abort()
				if !c.Writer.Written() {
					c.Header("Cache-Control", "no-store")
					c.JSON(http.StatusInternalServerError, define.Result{
						Code:      define.CodeServerError,
						Message:   "系统暂不可用",
						RequestID: requestID,
					})
				}
			}
		}()
		c.Next()
	}
}

// RequestTimeout 为普通 HTTP 请求设置统一 context deadline；长连接 SSE 路由不挂载此中间件。
func RequestTimeout(timeout time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		if timeout <= 0 {
			c.Next()
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// Serve 启动 HTTP 服务并在 ctx 取消时优雅排空在途请求，超时后强制关闭。
func Serve(ctx context.Context, listener net.Listener, handler http.Handler, shutdownTimeout time.Duration) error {
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	defer srv.Close()

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(listener) }()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
			<-errCh
			return fmt.Errorf("shutdown HTTP: %w", err)
		}
		<-errCh
		return nil
	}
}
