package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	"ragent-go/internal/app"
	"ragent-go/internal/config"
	"ragent-go/internal/define"
	"ragent-go/internal/infra/db"
	"ragent-go/internal/pkg/httpx"
	"ragent-go/internal/system"
)

func main() {
	configDir := flag.String("config-dir", "configs", "directory containing modular YAML config files")
	envFile := flag.String("env", ".env", "optional .env file path")
	migrateOnly := flag.Bool("migrate", false, "run database SQL migrations and exit")
	createUser := flag.String("create-user", "", "create a user account using RAGENT_INIT_PASSWORD and exit")
	flag.Parse()

	gin.SetMode(gin.ReleaseMode)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, *configDir, *envFile, *migrateOnly, strings.TrimSpace(*createUser)); err != nil {
		slog.Error("server exited with error", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, configDir, envFile string, migrateOnly bool, createUsername string) error {
	cfg, err := config.Load(configDir, envFile)
	if err != nil {
		return err
	}

	if migrateOnly {
		return runMigrations(ctx, cfg.Database)
	}
	if createUsername != "" {
		return runCreateUser(ctx, cfg, createUsername, os.Getenv("RAGENT_INIT_PASSWORD"))
	}

	application, err := app.New(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = application.Close() }()
	return application.Run(ctx)
}

func runMigrations(ctx context.Context, dbCfg define.DatabaseConfig) error {
	gormDB, err := db.Open(ctx, dbCfg)
	if err != nil {
		return err
	}
	defer func() {
		if sqlDB, dbErr := gormDB.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	}()
	if err := db.MigrateUp(ctx, gormDB); err != nil {
		return err
	}
	slog.Info("database migrations applied successfully")
	return nil
}

func runCreateUser(ctx context.Context, cfg define.Config, username, password string) error {
	httpx.RegisterValidators()
	req := define.CreateUserRequest{Username: username, Password: password}
	if err := binding.Validator.ValidateStruct(req); err != nil || !define.UsernamePattern.MatchString(username) {
		return fmt.Errorf("invalid username or RAGENT_INIT_PASSWORD (username: 3..64 ASCII, password: 12..72 bytes)")
	}
	gormDB, err := db.Open(ctx, cfg.Database)
	if err != nil {
		return err
	}
	tx := db.NewTxManager(gormDB)
	defer func() { _ = tx.Close() }()

	svc := system.NewAuthService(system.NewRepository(tx), cfg.Auth, slog.Default())
	userID, err := svc.CreateUser(ctx, req)
	if err != nil {
		return err
	}
	slog.Info("user created", "user_id", userID, "username", username)
	return nil
}
