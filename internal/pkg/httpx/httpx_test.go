package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"ragent-go/internal/define"
)

func TestSSEWriter_JSONAndRawDone(t *testing.T) {
	rec := httptest.NewRecorder()
	sse, err := NewSSEWriter(rec, time.Second)
	if err != nil {
		t.Fatalf("NewSSEWriter: %v", err)
	}
	if err := sse.SendJSON("meta", map[string]string{"taskId": "t1"}); err != nil {
		t.Fatal(err)
	}
	if err := sse.SendRaw("done", define.AgentSSEDonePayload); err != nil {
		t.Fatal(err)
	}
	sse.Close()
	_ = sse.SendRaw("message", "dropped")

	body := rec.Body.String()
	if !strings.Contains(body, "event: meta\ndata: {\"taskId\":\"t1\"}\n\n") {
		t.Fatalf("missing meta frame: %q", body)
	}
	if !strings.Contains(body, "event: done\ndata: [DONE]\n\n") {
		t.Fatalf("missing raw [DONE] frame: %q", body)
	}
	if strings.Contains(body, "dropped") {
		t.Fatalf("closed writer should drop late writes: %q", body)
	}
}

func TestRequestTimeoutAndRecovery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequestLog(nil), Recovery(nil), RequestTimeout(15*time.Millisecond))
	r.GET("/timeout", func(c *gin.Context) {
		<-c.Request.Context().Done()
		if !errors.Is(c.Request.Context().Err(), context.DeadlineExceeded) {
			t.Errorf("expected deadline exceeded, got %v", c.Request.Context().Err())
		}
		OK(c, "timedout")
	})
	r.GET("/panic", func(c *gin.Context) {
		panic("boom")
	})

	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/timeout", nil))
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w1.Code)
	}

	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/panic", nil))
	if w2.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on panic, got %d", w2.Code)
	}
	var res define.Result
	if err := json.Unmarshal(w2.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Code != define.CodeServerError || strings.Contains(res.Message, "boom") {
		t.Fatalf("panic response leaked detail or wrong code: %+v", res)
	}
}
