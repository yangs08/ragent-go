package system

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"

	"golang.org/x/crypto/bcrypt"

	"ragent-go/internal/define"
	"ragent-go/internal/pkg/ctxx"
	"ragent-go/internal/pkg/httpx"
)

// AuthService 组织账号登录、会话认证、注销与账号创建，绝不接触 HTTP context 或全局变量。
type AuthService struct {
	repo      *Repository
	cfg       define.AuthConfig
	logger    *slog.Logger
	dummyHash []byte
}

func NewAuthService(repo *Repository, cfg define.AuthConfig, logger *slog.Logger) *AuthService {
	if logger == nil {
		logger = slog.Default()
	}
	return &AuthService{repo: repo, cfg: cfg, logger: logger}
}

// Init 在接收请求前检查认证表并生成只读 dummyHash，防止未知账号路径被时序枚举。
func (s *AuthService) Init(ctx context.Context) error {
	if err := s.repo.CheckSchema(ctx); err != nil {
		return define.ServerError("auth schema unavailable; run with -migrate", "check auth schema", err)
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte(rand.Text()), bcrypt.DefaultCost)
	if err != nil {
		return define.ServerError("认证服务暂不可用", "prepare dummy hash", err)
	}
	s.dummyHash = dummy
	return nil
}

func (s *AuthService) Login(ctx context.Context, req define.LoginRequest) (define.LoginResult, error) {
	user, err := s.repo.FindUserByUsername(ctx, req.Username)
	if err != nil {
		return define.LoginResult{}, define.ServerError("认证服务暂不可用", "find login user", err)
	}
	hash := s.dummyHash
	if user != nil {
		hash = []byte(user.PasswordHash)
	}
	mismatch := bcrypt.CompareHashAndPassword(hash, []byte(req.Password))
	if user == nil || mismatch != nil {
		return define.LoginResult{}, define.ClientError("用户名或密码错误")
	}
	if err := ctx.Err(); err != nil {
		return define.LoginResult{}, define.ServerError("认证服务暂不可用", "check login deadline", err)
	}
	token, err := NewSessionToken()
	if err != nil {
		return define.LoginResult{}, define.ServerError("认证服务暂不可用", "generate session token", err)
	}
	if err := s.repo.CreateSession(ctx, TokenHash(token), user.ID, s.cfg.SessionTTL); err != nil {
		return define.LoginResult{}, define.ServerError("认证服务暂不可用", "create session", err)
	}
	// 附带清理最多 100 条过期会话；清理失败只记录警告，不影响已成功的登录。
	if err := s.repo.CleanupExpiredSessions(ctx); err != nil {
		s.logger.WarnContext(ctx, "session cleanup failed", httpx.FailureAttrs("cleanup expired sessions", err)...)
	}
	return define.LoginResult{UserID: user.ID, Token: token}, nil
}

func (s *AuthService) Authenticate(ctx context.Context, token string) (define.User, error) {
	if !ValidToken(token) {
		return define.User{}, define.ClientError("未登录或登录已过期")
	}
	user, err := s.repo.FindUserByTokenHash(ctx, TokenHash(token))
	if err != nil {
		return define.User{}, define.ServerError("认证服务暂不可用", "authenticate session", err)
	}
	if user == nil {
		return define.User{}, define.ClientError("未登录或登录已过期")
	}
	return *user, nil
}

func (s *AuthService) Logout(ctx context.Context, token string) error {
	user, err := ctxx.RequireUser(ctx)
	if err != nil || !ValidToken(token) {
		return define.ClientError("未登录或登录已过期")
	}
	if err := s.repo.DeleteSession(ctx, TokenHash(token), user.ID); err != nil {
		return define.ServerError("认证服务暂不可用", "delete session", err)
	}
	return nil
}

// CreateUser 创建新用户（仅持久化 bcrypt 哈希）。
func (s *AuthService) CreateUser(ctx context.Context, req define.CreateUserRequest) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		return "", define.ServerError("账号服务暂不可用", "hash password", err)
	}
	row := &userRow{
		ID:           rand.Text(),
		Username:     req.Username,
		PasswordHash: string(hash),
	}
	if err := s.repo.CreateUser(ctx, row); err != nil {
		if errors.Is(err, ErrConflict) {
			return "", define.ClientError("用户名已存在")
		}
		return "", define.ServerError("账号服务暂不可用", "create user", err)
	}
	return row.ID, nil
}
