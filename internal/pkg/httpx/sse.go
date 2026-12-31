package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// ErrStreamingUnsupported 表示当前 ResponseWriter 不支持 http.Flusher。
var ErrStreamingUnsupported = errors.New("response writer does not support flushing")

// SSEWriter 提供线程安全、带单帧写出期限保护的 SSE 推流器。
type SSEWriter struct {
	w            http.ResponseWriter
	flusher      http.Flusher
	rc           *http.ResponseController
	writeTimeout time.Duration
	mu           sync.Mutex
	closed       bool
}

// NewSSEWriter 提交 SSE 响应头并立即 Flush；调用后不得再写 JSON Result。
func NewSSEWriter(w http.ResponseWriter, writeTimeout time.Duration) (*SSEWriter, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, ErrStreamingUnsupported
	}
	if writeTimeout <= 0 {
		writeTimeout = 10 * time.Second
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-store")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	return &SSEWriter{
		w:            w,
		flusher:      flusher,
		rc:           http.NewResponseController(w),
		writeTimeout: writeTimeout,
	}, nil
}

// SendJSON 序列化 JSON 载荷并发送一帧 SSE 事件。
func (s *SSEWriter) SendJSON(event string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal sse event %q: %w", event, err)
	}
	return s.SendRaw(event, string(raw))
}

// SendRaw 按原始文本发送一帧 SSE 事件（如 done 帧的 [DONE] 哨兵）。
func (s *SSEWriter) SendRaw(event, raw string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	// 底层测试替身（如 httptest.ResponseRecorder）不支持 SetWriteDeadline 时忽略 ErrUnsupported。
	if err := s.rc.SetWriteDeadline(time.Now().Add(s.writeTimeout)); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return err
	}
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, raw); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}

// Close 标记流关闭，后续迟到写入安全忽略。
func (s *SSEWriter) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
}
