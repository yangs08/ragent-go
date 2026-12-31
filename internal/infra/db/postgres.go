package db

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"strconv"

	"github.com/pressly/goose/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"ragent-go/internal/define"
	"ragent-go/internal/pkg/ctxx"
	"ragent-go/migrations"
)

// Open 建立 PostgreSQL 连接池并校验连通性；远程地址强制要求 verify-full TLS。
func Open(ctx context.Context, cfg define.DatabaseConfig) (*gorm.DB, error) {
	if !cfg.Enabled {
		return nil, errors.New("database is disabled; set RAGENT_DB_ENABLED=true")
	}
	ip := net.ParseIP(cfg.Host)
	local := cfg.Host == "localhost" || (ip != nil && ip.IsLoopback())
	if cfg.SSLMode != "verify-full" && !(local && cfg.SSLMode == "disable") {
		return nil, errors.New("database requires sslmode=verify-full except loopback may disable TLS")
	}

	endpoint := url.URL{
		Scheme: "postgres",
		Host:   net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		Path:   "/" + cfg.Name,
		User:   url.UserPassword(cfg.User, cfg.Password),
	}
	q := endpoint.Query()
	q.Set("sslmode", cfg.SSLMode)
	q.Set("connect_timeout", strconv.Itoa(int(math.Ceil(cfg.ConnectTimeout.Seconds()))))
	endpoint.RawQuery = q.Encode()

	gormDB, err := gorm.Open(postgres.Open(endpoint.String()), &gorm.Config{
		DisableAutomaticPing: true,
		Logger:               logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, errors.New("initialize database connection failed")
	}
	pool, err := gormDB.DB()
	if err != nil {
		return nil, errors.New("initialize database pool failed")
	}
	pool.SetMaxOpenConns(cfg.MaxOpenConns)
	pool.SetMaxIdleConns(cfg.MaxIdleConns)
	pool.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	pool.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)

	pingCtx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer cancel()
	if err := pool.PingContext(pingCtx); err != nil {
		_ = pool.Close()
		if pingCtx.Err() != nil {
			return nil, pingCtx.Err()
		}
		return nil, errors.New("database connection failed; verify address and credentials")
	}
	return gormDB, nil
}

// MigrateUp 使用内嵌 SQL 迁移文件执行 goose Up。
func MigrateUp(ctx context.Context, gormDB *gorm.DB) error {
	sqlDB, err := gormDB.DB()
	if err != nil {
		return fmt.Errorf("unwrap sql.DB: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.Files)
	if err != nil {
		return fmt.Errorf("init goose provider: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("run migrations up: %w", err)
	}
	return nil
}

// TxManager 显式持有 *gorm.DB，为各业务域 Repository 提供干净连接与事务上下文透传，替代全局变量。
type TxManager struct {
	db *gorm.DB
}

// NewTxManager 创建显式依赖注入的数据库会话管理器。
func NewTxManager(gormDB *gorm.DB) *TxManager {
	return &TxManager{db: gormDB}
}

// Conn 返回绑定了 ctx 的独立 GORM 会话；若 ctx 内已有事务则自动复用该事务。
func (m *TxManager) Conn(ctx context.Context) *gorm.DB {
	conn := m.db
	if tx, ok := ctxx.TxFromContext(ctx); ok {
		conn = tx
	}
	return conn.Session(&gorm.Session{NewDB: true, Context: ctx})
}

// Transaction 在 GORM 事务中执行回调，并将事务通过 ctxx.WithTx 注入 txCtx。
func (m *TxManager) Transaction(ctx context.Context, fn func(txCtx context.Context) error) error {
	return m.Conn(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(ctxx.WithTx(ctx, tx))
	})
}

// Close 关闭底层 SQL 连接池。
func (m *TxManager) Close() error {
	if m == nil || m.db == nil {
		return nil
	}
	pool, err := m.db.DB()
	if err != nil {
		return err
	}
	return pool.Close()
}
