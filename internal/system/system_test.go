package system

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"ragent-go/internal/define"
	"ragent-go/internal/pkg/httpx"
)

func TestSessionTokenRoundTrip(t *testing.T) {
	token, err := NewSessionToken()
	if err != nil {
		t.Fatal(err)
	}
	if !ValidToken(token) || ValidToken("bad-token") {
		t.Fatalf("unexpected ValidToken behavior for %q", token)
	}
	if len(TokenHash(token)) != 64 {
		t.Fatalf("expected 64-char sha256 hex digest")
	}
}

func TestLoginLimiter_PerIPQuota(t *testing.T) {
	limiter := NewLoginLimiter(define.AuthConfig{
		LoginWindow:   time.Minute,
		LoginAttempts: 2,
	})
	if !limiter.Allow("10.0.0.1") || !limiter.Allow("10.0.0.1") {
		t.Fatal("first two attempts should be allowed")
	}
	if limiter.Allow("10.0.0.1") {
		t.Fatal("third attempt within window should be rejected")
	}
	if !limiter.Allow("10.0.0.2") {
		t.Fatal("independent IP should have its own quota")
	}
}

func TestHandler_LoginRejectsInvalidUsernameBeforeDB(t *testing.T) {
	httpx.RegisterValidators()
	gin.SetMode(gin.TestMode)
	h := NewHandler(nil, NewLoginLimiter(define.AuthConfig{}), time.Second, nil)
	r := gin.New()
	r.POST("/auth/login", h.Login)

	for _, username := range []string{"_alice", "用户abc", "alice smith", "alice@host"} {
		body, _ := json.Marshal(define.LoginRequest{Username: username, Password: "valid-password"})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/auth/login", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		var res define.Result
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK || res.Code != define.CodeClientError || res.Message != "用户名或密码错误" {
			t.Fatalf("username %q unexpected response: %d %+v", username, w.Code, res)
		}
	}
}
