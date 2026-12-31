package system

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"ragent-go/internal/define"
	"ragent-go/internal/infra/db"
)

// ErrConflict 表示唯一键冲突（如用户名已存在）。
var ErrConflict = errors.New("record already exists")

type userRow struct {
	ID           string    `gorm:"column:id;primaryKey"`
	Username     string    `gorm:"column:username"`
	PasswordHash string    `gorm:"column:password_hash" json:"-"`
	CreatedAt    time.Time `gorm:"column:created_at;->"`
	UpdatedAt    time.Time `gorm:"column:updated_at;->"`
}

func (userRow) TableName() string { return "users" }

type sessionRow struct {
	TokenHash string    `gorm:"column:token_hash;primaryKey" json:"-"`
	UserID    string    `gorm:"column:user_id"`
	ExpiresAt time.Time `gorm:"column:expires_at"`
	CreatedAt time.Time `gorm:"column:created_at;->"`
}

func (sessionRow) TableName() string { return "auth_sessions" }

// Repository 封装 users 与 auth_sessions 表查询，通过 TxManager 显式注入数据库连接。
type Repository struct {
	tx *db.TxManager
}

func NewRepository(tx *db.TxManager) *Repository {
	return &Repository{tx: tx}
}

func (r *Repository) CheckSchema(ctx context.Context) error {
	if err := r.tx.Conn(ctx).Exec("SELECT id, username, password_hash FROM users LIMIT 0").Error; err != nil {
		return err
	}
	return r.tx.Conn(ctx).Exec("SELECT token_hash, user_id, expires_at FROM auth_sessions LIMIT 0").Error
}

func (r *Repository) FindUserByUsername(ctx context.Context, username string) (*userRow, error) {
	var u userRow
	err := r.tx.Conn(ctx).Model(&userRow{}).Where("username = ?", username).Take(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *Repository) CreateUser(ctx context.Context, u *userRow) error {
	err := r.tx.Conn(ctx).Create(u).Error
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrConflict
	}
	return err
}

func (r *Repository) CreateSession(ctx context.Context, tokenHash, userID string, ttl time.Duration) error {
	// 统一使用数据库时钟计算过期时间，避免多节点时钟偏差。
	return r.tx.Conn(ctx).Model(&sessionRow{}).Create(map[string]any{
		"token_hash": tokenHash,
		"user_id":    userID,
		"expires_at": gorm.Expr("CURRENT_TIMESTAMP + (? * INTERVAL '1 second')", ttl.Seconds()),
	}).Error
}

func (r *Repository) FindUserByTokenHash(ctx context.Context, tokenHash string) (*define.User, error) {
	var user define.User
	res := r.tx.Conn(ctx).
		Table("auth_sessions AS s").
		Select("u.id, u.username").
		Joins("JOIN users AS u ON u.id = s.user_id").
		Where("s.token_hash = ? AND s.expires_at > CURRENT_TIMESTAMP", tokenHash).
		Scan(&user)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	return &user, nil
}

func (r *Repository) DeleteSession(ctx context.Context, tokenHash, userID string) error {
	return r.tx.Conn(ctx).
		Where("token_hash = ? AND user_id = ?", tokenHash, userID).
		Delete(&sessionRow{}).Error
}

func (r *Repository) CleanupExpiredSessions(ctx context.Context) error {
	return r.tx.Conn(ctx).Exec(
		"DELETE FROM auth_sessions WHERE token_hash IN (SELECT token_hash FROM auth_sessions WHERE expires_at <= CURRENT_TIMESTAMP LIMIT 100)",
	).Error
}
