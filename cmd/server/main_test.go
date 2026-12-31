package main

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
)

func setupEnv(t *testing.T, values map[string]string) {
	t.Helper()
	t.Chdir(t.TempDir())
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if strings.HasPrefix(key, "RAGENT_") {
			t.Setenv(key, "")
		}
	}
	for k, v := range values {
		t.Setenv(k, v)
	}
}

func TestRunRejectsInvalidAddr(t *testing.T) {
	setupEnv(t, map[string]string{"RAGENT_HTTP_ADDR": "bad"})
	if err := run(context.Background(), "configs", "", false, ""); err == nil {
		t.Fatal("expected invalid address error")
	}
}

func TestRunReportsBindFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	setupEnv(t, map[string]string{"RAGENT_HTTP_ADDR": ln.Addr().String()})
	if err := run(context.Background(), "configs", "", false, ""); err == nil {
		t.Fatal("expected bind failure on occupied port")
	}
}

func TestRunCleanShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	setupEnv(t, map[string]string{"RAGENT_HTTP_ADDR": addr})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, "configs", "", false, ""); err != nil {
		t.Fatalf("clean shutdown failed: %v", err)
	}
}
