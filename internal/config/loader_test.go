package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoad_ModularYAMLAndEnvOverrides(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yaml"), []byte("http_addr: 127.0.0.1:9090\nbase_path: /api/ragent/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rag.yaml"), []byte("default_top_k: 8\nrecall_budget: 20\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("RAGENT_MODEL_API_KEY", "secret-from-env")
	t.Setenv("RAGENT_HTTP_ADDR", "127.0.0.1:18080")

	cfg, err := Load(dir, "")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Server.HTTPAddr != "127.0.0.1:18080" {
		t.Fatalf("expected env override addr, got %q", cfg.Server.HTTPAddr)
	}
	if cfg.Server.BasePath != "/api/ragent" {
		t.Fatalf("expected normalized base_path '/api/ragent', got %q", cfg.Server.BasePath)
	}
	if cfg.AI.APIKey != "secret-from-env" {
		t.Fatalf("expected APIKey from env, got %q", cfg.AI.APIKey)
	}
	if cfg.RAG.DefaultTopK != 8 || cfg.RAG.RecallBudget != 20 {
		t.Fatalf("unexpected rag config: %+v", cfg.RAG)
	}
}

func TestLoad_RejectsInvalidRAGBudget(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rag.yaml"), []byte("default_top_k: 50\nrecall_budget: 10\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir, ""); err == nil {
		t.Fatal("expected invalid rag budget error")
	}
}
