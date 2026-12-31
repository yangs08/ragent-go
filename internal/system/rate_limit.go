package system

import (
	"sync"
	"time"

	"golang.org/x/time/rate"

	"ragent-go/internal/define"
)

const maxLoginIPs = 1024

type loginEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// LoginLimiter 按客户端 IP 执行进程内令牌桶登录限流，配置显式注入，不依赖全局状态。
type LoginLimiter struct {
	cfg         define.AuthConfig
	mu          sync.Mutex
	entries     map[string]loginEntry
	nextCleanup time.Time
}

func NewLoginLimiter(cfg define.AuthConfig) *LoginLimiter {
	if cfg.LoginWindow <= 0 {
		cfg.LoginWindow = time.Minute
	}
	if cfg.LoginAttempts <= 0 {
		cfg.LoginAttempts = 10
	}
	return &LoginLimiter{
		cfg:     cfg,
		entries: make(map[string]loginEntry),
	}
}

// Allow 判断指定客户端 IP 本次登录尝试是否允许通过。
func (l *LoginLimiter) Allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	if !now.Before(l.nextCleanup) {
		idleTimeout := 2 * l.cfg.LoginWindow
		for key, entry := range l.entries {
			if now.Sub(entry.lastSeen) > idleTimeout {
				delete(l.entries, key)
			}
		}
		l.nextCleanup = now.Add(l.cfg.LoginWindow)
	}

	entry, ok := l.entries[ip]
	if !ok {
		if len(l.entries) >= maxLoginIPs {
			return false
		}
		entry.limiter = rate.NewLimiter(
			rate.Limit(float64(l.cfg.LoginAttempts)/l.cfg.LoginWindow.Seconds()),
			l.cfg.LoginAttempts,
		)
	}
	entry.lastSeen = now
	l.entries[ip] = entry
	return entry.limiter.AllowN(now, 1)
}
