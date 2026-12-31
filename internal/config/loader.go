package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	env "github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
	"go.yaml.in/yaml/v3"

	"ragent-go/internal/define"
)

// Load 按优先级“默认值 < 模块 YAML < .env < 系统环境变量”加载配置并执行启动校验。
// 新增配置域只需在 modules 列表加一行，无需手工维护环境变量键表。
func Load(dir, envPath string) (define.Config, error) {
	var cfg define.Config
	if err := env.ParseWithOptions(&cfg, env.Options{Environment: map[string]string{}}); err != nil {
		return define.Config{}, fmt.Errorf("parse default config: %w", err)
	}

	modules := []struct {
		file   string
		target any
	}{
		{"server.yaml", &cfg.Server},
		{"database.yaml", &cfg.Database},
		{"auth.yaml", &cfg.Auth},
		{"ai.yaml", &cfg.AI},
		{"rag.yaml", &cfg.RAG},
		{"agent.yaml", &cfg.Agent},
	}
	for _, m := range modules {
		if err := readYAML(filepath.Join(dir, m.file), m.target); err != nil {
			return define.Config{}, err
		}
	}

	overrides, err := loadEnvOverrides(envPath)
	if err != nil {
		return define.Config{}, err
	}
	// 默认值已在 YAML 前填充；此处仅应用显式设置的环境变量，避免默认值反盖 YAML 中的零值。
	if err := env.ParseWithOptions(&cfg, env.Options{
		Environment:         overrides,
		DefaultValueTagName: "_defaults_already_loaded",
	}); err != nil {
		return define.Config{}, fmt.Errorf("parse environment overrides: %w", err)
	}

	cfg.Server.BasePath = normalizeBasePath(cfg.Server.BasePath)
	if err := validate(cfg); err != nil {
		return define.Config{}, err
	}
	return cfg, nil
}

func readYAML(path string, target any) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open config %s: %w", filepath.Base(path), err)
	}
	defer f.Close()

	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(target); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("invalid YAML in %s: %w", filepath.Base(path), err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("config %s must contain a single YAML document", filepath.Base(path))
	}
	return nil
}

func loadEnvOverrides(envPath string) (map[string]string, error) {
	merged := make(map[string]string)
	if envPath != "" {
		dotenvValues, err := godotenv.Read(envPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read %s: %w", envPath, err)
		}
		for k, v := range dotenvValues {
			if strings.TrimSpace(v) != "" {
				merged[k] = v
			}
		}
	}
	for _, entry := range os.Environ() {
		k, v, ok := strings.Cut(entry, "=")
		if ok && v != "" && strings.HasPrefix(k, "RAGENT_") {
			merged[k] = v
		}
	}
	return merged, nil
}

func normalizeBasePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return strings.TrimRight(p, "/")
}

func validate(cfg define.Config) error {
	if cfg.RAG.RecallBudget > 0 && cfg.RAG.DefaultTopK > cfg.RAG.RecallBudget {
		return fmt.Errorf("rag.default_top_k (%d) must not exceed rag.recall_budget (%d)", cfg.RAG.DefaultTopK, cfg.RAG.RecallBudget)
	}
	if cfg.Agent.MaxIterations <= 0 {
		return errors.New("agent.max_iterations must be positive")
	}
	if cfg.Agent.MaxToolCalls <= 0 {
		return errors.New("agent.max_tool_calls must be positive")
	}
	return nil
}
