package ctxx

import (
	"context"
	"strings"

	"gorm.io/gorm"

	"ragent-go/internal/define"
)

type (
	userKey struct{}
	txKey   struct{}
)

// WithUser 将服务端认证后的可信用户写入请求上下文。
func WithUser(ctx context.Context, user define.User) context.Context {
	return context.WithValue(ctx, userKey{}, user)
}

// RequireUser 从上下文提取可信用户；缺失或为空时返回未登录业务错误。
func RequireUser(ctx context.Context) (define.User, error) {
	user, ok := ctx.Value(userKey{}).(define.User)
	if !ok || strings.TrimSpace(user.ID) == "" {
		return define.User{}, define.ClientError("未登录或登录已过期")
	}
	return user, nil
}

// WithTx 将当前数据库事务绑定到局部 context；nil 事务直接 panic 防止静默回退默认连接。
func WithTx(ctx context.Context, tx *gorm.DB) context.Context {
	if tx == nil {
		panic("ctxx.WithTx: nil transaction")
	}
	return context.WithValue(ctx, txKey{}, tx)
}

// TxFromContext 提取当前上下文绑定的事务连接（若存在）。
func TxFromContext(ctx context.Context) (*gorm.DB, bool) {
	tx, ok := ctx.Value(txKey{}).(*gorm.DB)
	return tx, ok && tx != nil
}
