package define

import "regexp"

// UsernamePattern 约束用户名为 3..64 位 ASCII 字母数字及 _.-，且首位必须是字母或数字。
var UsernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{2,63}$`)

// User 表示经过服务端会话校验后的可信用户身份。
type User struct {
	ID       string `json:"userId"`
	Username string `json:"username,omitempty"`
}

// LoginRequest 对应 POST /auth/login 入参；密码上限 72 字节以匹配 bcrypt 上限。
type LoginRequest struct {
	Username string `json:"username" binding:"required,notblank,min=3,max=64"`
	Password string `json:"password" binding:"required,maxbytes=72"`
}

// LoginResult 对应 POST /auth/login 成功返回。
type LoginResult struct {
	UserID string `json:"userId"`
	Token  string `json:"token"`
}

// CreateUserRequest 用于管理员/运维创建账号。
type CreateUserRequest struct {
	Username string `json:"username" binding:"required,notblank,min=3,max=64"`
	Password string `json:"password" binding:"required,notblank,minbytes=12,maxbytes=72"`
}
