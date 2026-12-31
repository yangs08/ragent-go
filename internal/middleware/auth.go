package middleware

import (
	"context"

	"github.com/gin-gonic/gin"

	"ragent-go/internal/bootstrap"
	"ragent-go/internal/common"
	"ragent-go/internal/define"
	"ragent-go/internal/service"
)

// RequireLogin verifies a raw Authorization token, then binds the trusted user.
// Future chat and conversation routes must use this same middleware.
func RequireLogin() gin.HandlerFunc {
	return func(c *gin.Context) {
		values := c.Request.Header.Values("Authorization")
		if len(values) != 1 {
			common.OutputError(c, define.ClientError("未登录或登录已过期"))
			return
		}
		authCtx := c.Request.Context()
		var cancel context.CancelFunc
		if timeout := bootstrap.Config.Server.RequestTimeout; timeout > 0 {
			authCtx, cancel = context.WithTimeout(authCtx, timeout)
		}
		user, err := service.Auth.Authenticate(authCtx, values[0])
		if cancel != nil {
			cancel()
		}
		if err != nil {
			common.OutputError(c, err)
			return
		}
		c.Request = c.Request.WithContext(common.WithUser(c.Request.Context(), user))
		c.Next()
	}
}
