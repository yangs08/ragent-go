package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino-ext/components/model/openai"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"ragent-go/internal/define"
)

// CircuitState 表示单个模型候选的三态熔断状态。
type CircuitState int

const (
	StateClosed CircuitState = iota
	StateOpen
	StateHalfOpen
)

// CallPermit 标记本次调用是否占用了半开探测名额。
type CallPermit struct {
	ModelID  string
	HalfOpen bool
}

// HealthConfig 控制熔断阈值与打开时长。
type HealthConfig struct {
	FailureThreshold int
	OpenDuration     time.Duration
}

type modelHealth struct {
	state           CircuitState
	consecutiveFail int
	openedAt        time.Time
	halfOpenInUse   bool
}

// HealthStore 维护各候选模型的三态熔断器（Closed / Open / HalfOpen）。
type HealthStore struct {
	mu    sync.Mutex
	cfg   HealthConfig
	now   func() time.Time
	items map[string]*modelHealth
}

func NewHealthStore(cfg HealthConfig) *HealthStore {
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = 3
	}
	if cfg.OpenDuration <= 0 {
		cfg.OpenDuration = 30 * time.Second
	}
	return &HealthStore{cfg: cfg, now: time.Now, items: make(map[string]*modelHealth)}
}

func (s *HealthStore) getOrCreateLocked(id string) *modelHealth {
	h, ok := s.items[id]
	if !ok {
		h = &modelHealth{state: StateClosed}
		s.items[id] = h
	}
	return h
}

func (s *HealthStore) AllowCall(id string) *CallPermit {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.getOrCreateLocked(id)
	switch h.state {
	case StateClosed:
		return &CallPermit{ModelID: id}
	case StateOpen:
		if s.now().Sub(h.openedAt) >= s.cfg.OpenDuration {
			h.state = StateHalfOpen
			h.halfOpenInUse = true
			return &CallPermit{ModelID: id, HalfOpen: true}
		}
		return nil
	case StateHalfOpen:
		if h.halfOpenInUse {
			return nil
		}
		h.halfOpenInUse = true
		return &CallPermit{ModelID: id, HalfOpen: true}
	default:
		return nil
	}
}

func (s *HealthStore) MarkSuccess(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.getOrCreateLocked(id)
	h.state = StateClosed
	h.consecutiveFail = 0
	h.halfOpenInUse = false
}

func (s *HealthStore) MarkFailure(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.getOrCreateLocked(id)
	h.consecutiveFail++
	if h.state == StateHalfOpen || h.consecutiveFail >= s.cfg.FailureThreshold {
		h.state = StateOpen
		h.openedAt = s.now()
		h.halfOpenInUse = false
	}
}

// ReleaseHalfOpenPermit 在用户取消或内容审核拒收时归还半开名额，避免误伤健康状态。
func (s *HealthStore) ReleaseHalfOpenPermit(p *CallPermit) {
	if p == nil || !p.HalfOpen {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.items[p.ModelID]; ok && h.state == StateHalfOpen {
		h.halfOpenInUse = false
	}
}

func (s *HealthStore) State(id string) CircuitState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.items[id]; ok {
		return h.state
	}
	return StateClosed
}

// NewChatModel 创建原生 Eino OpenAI 兼容聊天模型客户端，并用 RoutingChatModel 包装首包超时与熔断能力。
func NewChatModel(ctx context.Context, cfg define.AIConfig, health *HealthStore) (einomodel.ToolCallingChatModel, error) {
	var tokenLimit *int
	if cfg.MaxCompletionTokens > 0 {
		limit := cfg.MaxCompletionTokens
		tokenLimit = &limit
	}
	client, err := openai.NewChatModel(ctx, &openai.ChatModelConfig{
		BaseURL:             cfg.BaseURL,
		Model:               cfg.Model,
		APIKey:              cfg.APIKey,
		Timeout:             cfg.Timeout,
		MaxCompletionTokens: tokenLimit,
	})
	if err != nil {
		return nil, wrapProviderError(ctx, "create chat model", err)
	}
	if health == nil {
		health = NewHealthStore(HealthConfig{})
	}
	target := define.ModelTarget{ID: "default", Provider: "openai_compat", Model: cfg.Model, Priority: 1}
	return NewRoutingChatModel(
		[]define.ModelTarget{target},
		map[string]einomodel.ToolCallingChatModel{target.ID: client},
		health,
		cfg.FirstTokenTimeout,
	), nil
}

// 编译期断言：RoutingChatModel 实现 Eino ToolCallingChatModel，可直接接入 compose 与 adk。
var _ einomodel.ToolCallingChatModel = (*RoutingChatModel)(nil)

// RoutingChatModel 在 Eino 模型接口之上叠加候选降级、三态熔断、空响应防护与流式首包超时探测。
type RoutingChatModel struct {
	targets           []define.ModelTarget
	clients           map[string]einomodel.ToolCallingChatModel
	health            *HealthStore
	firstTokenTimeout time.Duration
}

func NewRoutingChatModel(
	targets []define.ModelTarget,
	clients map[string]einomodel.ToolCallingChatModel,
	health *HealthStore,
	firstTokenTimeout time.Duration,
) *RoutingChatModel {
	return &RoutingChatModel{
		targets:           append([]define.ModelTarget(nil), targets...),
		clients:           clients,
		health:            health,
		firstTokenTimeout: firstTokenTimeout,
	}
}

func (m *RoutingChatModel) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	return m.execute(ctx, func(ctx context.Context, client einomodel.ToolCallingChatModel) (*schema.Message, error) {
		msg, err := client.Generate(ctx, input, opts...)
		if err != nil {
			return nil, err
		}
		if msg == nil || (strings.TrimSpace(msg.Content) == "" && len(msg.ToolCalls) == 0) {
			return nil, define.ErrEmptyModelResponse
		}
		return msg, nil
	})
}

func (m *RoutingChatModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	return m.executeStream(ctx, func(ctx context.Context, client einomodel.ToolCallingChatModel) (*schema.StreamReader[*schema.Message], error) {
		raw, err := client.Stream(ctx, input, opts...)
		if err != nil {
			return nil, err
		}
		if m.firstTokenTimeout <= 0 {
			return raw, nil
		}
		return probeFirstToken(ctx, raw, m.firstTokenTimeout)
	})
}

func (m *RoutingChatModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	bound := make(map[string]einomodel.ToolCallingChatModel, len(m.clients))
	for id, client := range m.clients {
		next, err := client.WithTools(tools)
		if err != nil {
			return nil, fmt.Errorf("bind tools on candidate %q: %w", id, err)
		}
		bound[id] = next
	}
	return &RoutingChatModel{
		targets:           m.targets,
		clients:           bound,
		health:            m.health,
		firstTokenTimeout: m.firstTokenTimeout,
	}, nil
}

func (m *RoutingChatModel) execute(ctx context.Context, call func(context.Context, einomodel.ToolCallingChatModel) (*schema.Message, error)) (*schema.Message, error) {
	return runWithFallback(ctx, m.targets, m.clients, m.health, call)
}

func (m *RoutingChatModel) executeStream(ctx context.Context, call func(context.Context, einomodel.ToolCallingChatModel) (*schema.StreamReader[*schema.Message], error)) (*schema.StreamReader[*schema.Message], error) {
	return runWithFallback(ctx, m.targets, m.clients, m.health, call)
}

func runWithFallback[T any](
	ctx context.Context,
	targets []define.ModelTarget,
	clients map[string]einomodel.ToolCallingChatModel,
	health *HealthStore,
	call func(context.Context, einomodel.ToolCallingChatModel) (T, error),
) (T, error) {
	var zero T
	var lastErr error
	for _, target := range targets {
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		client, ok := clients[target.ID]
		if !ok || client == nil {
			continue
		}
		permit := health.AllowCall(target.ID)
		if permit == nil {
			continue
		}
		val, err := call(ctx, client)
		if err == nil {
			health.MarkSuccess(target.ID)
			return val, nil
		}
		// 取消不是模型故障：不降级、不熔断，仅归还半开探测名额。
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			health.ReleaseHalfOpenPermit(permit)
			return zero, err
		}
		lastErr = err
		// 上游内容审核拒收说明节点在线：不计入熔断，尝试下一个候选。
		if errors.Is(err, define.ErrContentRejected) {
			health.ReleaseHalfOpenPermit(permit)
			continue
		}
		health.MarkFailure(target.ID)
	}
	if lastErr == nil {
		return zero, wrapProviderError(ctx, "route chat model", errors.New("no healthy model candidates"))
	}
	return zero, wrapProviderError(ctx, "route chat model", lastErr)
}

type probeResult struct {
	chunk *schema.Message
	err   error
}

// probeFirstToken 在限定时间内预读首个分片；卡死超时或直接 EOF 空流时关闭旧流触发候选降级。
func probeFirstToken(ctx context.Context, raw *schema.StreamReader[*schema.Message], timeout time.Duration) (*schema.StreamReader[*schema.Message], error) {
	ch := make(chan probeResult, 1)
	go func() {
		chunk, err := raw.Recv()
		ch <- probeResult{chunk: chunk, err: err}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		raw.Close()
		return nil, ctx.Err()
	case <-timer.C:
		raw.Close()
		return nil, define.ErrFirstTokenTimeout
	case first := <-ch:
		if first.err != nil {
			raw.Close()
			if errors.Is(first.err, io.EOF) {
				return nil, define.ErrEmptyModelResponse
			}
			return nil, first.err
		}
		sr, sw := schema.Pipe[*schema.Message](16)
		go func() {
			defer raw.Close()
			defer sw.Close()
			if sw.Send(first.chunk, nil) {
				return
			}
			for {
				if ctx.Err() != nil {
					sw.Send(nil, ctx.Err())
					return
				}
				chunk, err := raw.Recv()
				if errors.Is(err, io.EOF) {
					return
				}
				if err != nil {
					sw.Send(nil, err)
					return
				}
				if sw.Send(chunk, nil) {
					return
				}
			}
		}()
		return sr, nil
	}
}

func wrapProviderError(ctx context.Context, stage string, cause error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s: %w", stage, err)
	}
	return define.ServerError(define.ErrModelProvider.Error(), stage, errors.Join(define.ErrModelProvider, cause))
}
