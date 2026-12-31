package ai

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"ragent-go/internal/define"
)

type stubChatModel struct {
	genFn    func(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error)
	streamFn func(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error)
}

func (s *stubChatModel) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	return s.genFn(ctx, input, opts...)
}

func (s *stubChatModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	return s.streamFn(ctx, input, opts...)
}

func (s *stubChatModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return s, nil
}

func TestRoutingChatModel_CircuitBreakerAndFallback(t *testing.T) {
	now := time.Now()
	health := NewHealthStore(HealthConfig{FailureThreshold: 2, OpenDuration: 10 * time.Second})
	health.now = func() time.Time { return now }

	targets := []define.ModelTarget{
		{ID: "primary", Priority: 1},
		{ID: "backup", Priority: 2},
	}
	primaryCalls := 0
	clients := map[string]einomodel.ToolCallingChatModel{
		"primary": &stubChatModel{
			genFn: func(context.Context, []*schema.Message, ...einomodel.Option) (*schema.Message, error) {
				primaryCalls++
				return nil, errors.New("upstream 503")
			},
		},
		"backup": &stubChatModel{
			genFn: func(context.Context, []*schema.Message, ...einomodel.Option) (*schema.Message, error) {
				return schema.AssistantMessage("from-backup", nil), nil
			},
		},
	}

	router := NewRoutingChatModel(targets, clients, health, 0)
	for range 2 {
		msg, err := router.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
		if err != nil || msg.Content != "from-backup" {
			t.Fatalf("expected backup response, got msg=%+v err=%v", msg, err)
		}
	}
	if health.State("primary") != StateOpen {
		t.Fatalf("expected primary circuit StateOpen, got %v", health.State("primary"))
	}

	// Open 期间直接跳过 primary。
	if _, err := router.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
		t.Fatal(err)
	}
	if primaryCalls != 2 {
		t.Fatalf("expected primary skipped while open, got calls=%d", primaryCalls)
	}

	// 超过 OpenDuration 后进入半开探测并恢复。
	now = now.Add(11 * time.Second)
	clients["primary"] = &stubChatModel{
		genFn: func(context.Context, []*schema.Message, ...einomodel.Option) (*schema.Message, error) {
			return schema.AssistantMessage("primary-recovered", nil), nil
		},
	}
	msg, err := router.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil || msg.Content != "primary-recovered" || health.State("primary") != StateClosed {
		t.Fatalf("expected primary recovery, got msg=%+v state=%v err=%v", msg, health.State("primary"), err)
	}
}

func TestRoutingChatModel_FirstTokenTimeoutAndCancelSemantics(t *testing.T) {
	health := NewHealthStore(HealthConfig{FailureThreshold: 1, OpenDuration: time.Minute})
	targets := []define.ModelTarget{{ID: "slow"}, {ID: "fast"}}
	clients := map[string]einomodel.ToolCallingChatModel{
		"slow": &stubChatModel{
			streamFn: func(ctx context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
				sr, sw := schema.Pipe[*schema.Message](1)
				go func() {
					defer sw.Close()
					select {
					case <-time.After(300 * time.Millisecond):
						sw.Send(schema.AssistantMessage("late", nil), nil)
					case <-ctx.Done():
					}
				}()
				return sr, nil
			},
		},
		"fast": &stubChatModel{
			streamFn: func(_ context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
				sr, sw := schema.Pipe[*schema.Message](2)
				go func() {
					defer sw.Close()
					sw.Send(schema.AssistantMessage("ok", nil), nil)
				}()
				return sr, nil
			},
		},
	}

	router := NewRoutingChatModel(targets, clients, health, 30*time.Millisecond)
	stream, err := router.Stream(context.Background(), []*schema.Message{schema.UserMessage("ping")})
	if err != nil {
		t.Fatalf("expected failover on first-token timeout, got %v", err)
	}
	defer stream.Close()
	var full string
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		full += chunk.Content
	}
	if full != "ok" {
		t.Fatalf("expected 'ok', got %q", full)
	}

	// 用户取消不得触发降级或熔断。
	h2 := NewHealthStore(HealthConfig{FailureThreshold: 1, OpenDuration: time.Minute})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r2 := NewRoutingChatModel([]define.ModelTarget{{ID: "m1"}, {ID: "m2"}}, map[string]einomodel.ToolCallingChatModel{
		"m1": &stubChatModel{genFn: func(context.Context, []*schema.Message, ...einomodel.Option) (*schema.Message, error) {
			return nil, context.Canceled
		}},
		"m2": &stubChatModel{genFn: func(context.Context, []*schema.Message, ...einomodel.Option) (*schema.Message, error) {
			t.Fatal("must not fallback on context.Canceled")
			return nil, nil
		}},
	}, h2, 0)
	if _, err := r2.Generate(ctx, []*schema.Message{schema.UserMessage("hi")}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if h2.State("m1") != StateClosed {
		t.Fatalf("cancel must not trip breaker, got %v", h2.State("m1"))
	}
}
