package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"apiunit/internal/config"
	"apiunit/internal/secret"
)

func newSecurityTestServer(t *testing.T) *Server {
	t.Helper()
	box, err := secret.New(make([]byte, 32))
	if err != nil {
		t.Fatalf("secret: %v", err)
	}
	return &Server{
		cfg:   &config.Config{AuthPassword: "correct-password"},
		box:   box,
		login: newLoginGuard(),
	}
}

func doLogin(s *Server, password, proto string) *httptest.ResponseRecorder {
	body := strings.NewReader(`{"password":"` + password + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", body)
	if proto != "" {
		req.Header.Set("X-Forwarded-Proto", proto)
	}
	rec := httptest.NewRecorder()
	s.handleLogin(rec, req)
	return rec
}

func TestLoginCookieSecurityFlags(t *testing.T) {
	s := newSecurityTestServer(t)
	rec := doLogin(s, "correct-password", "https")
	if rec.Code != http.StatusOK {
		t.Fatalf("登录失败: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("期望 1 个 Cookie，得到 %d", len(cookies))
	}
	c := cookies[0]
	if !c.Secure {
		t.Fatal("HTTPS 请求下会话 Cookie 必须带 Secure")
	}
	if !c.HttpOnly {
		t.Fatal("会话 Cookie 必须带 HttpOnly")
	}
	if c.SameSite != http.SameSiteStrictMode {
		t.Fatal("会话 Cookie 必须是 SameSite=Strict")
	}
}

func TestLoginRateLimit(t *testing.T) {
	s := newSecurityTestServer(t)
	for i := 0; i < loginMaxFailures; i++ {
		if rec := doLogin(s, "wrong", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次错误密码应返回 401，得到 %d", i+1, rec.Code)
		}
	}
	rec := doLogin(s, "correct-password", "")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("封禁期内应返回 429，得到 %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("429 响应应带 Retry-After")
	}
}

// TestClientIPIgnoresSpoofedHeadersFromPublicPeer 验证公网直连时忽略伪造的代理头。
func TestClientIPIgnoresSpoofedHeadersFromPublicPeer(t *testing.T) {
	s := &Server{cfg: &config.Config{TrustProxyHeaders: true}}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	req.RemoteAddr = "203.0.113.9:1234"
	req.Header.Set("X-Real-IP", "1.2.3.4")
	req.Header.Set("X-Forwarded-For", "5.6.7.8")
	req.Header.Set("True-Client-IP", "9.9.9.9")
	if got := s.clientIP(req); got != "203.0.113.9" {
		t.Fatalf("clientIP = %q, want 203.0.113.9", got)
	}
}

// TestClientIPUsesProxyHeadersFromPrivatePeer 验证可信代理后取代理写入的真实 IP。
func TestClientIPUsesProxyHeadersFromPrivatePeer(t *testing.T) {
	s := &Server{cfg: &config.Config{TrustProxyHeaders: true}}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	req.RemoteAddr = "10.0.0.2:1234"
	req.Header.Set("X-Real-IP", "1.2.3.4")
	if got := s.clientIP(req); got != "1.2.3.4" {
		t.Fatalf("clientIP = %q, want 1.2.3.4", got)
	}
	req.Header.Set("X-Forwarded-For", "6.6.6.6, 5.5.5.5")
	if got := s.clientIP(req); got != "5.5.5.5" {
		t.Fatalf("clientIP = %q, want 5.5.5.5", got)
	}
	// XFF 与 X-Real-IP 同时存在时，以可信代理追加的 XFF 最后一跳为准。
	req.Header.Set("X-Real-IP", "1.2.3.4")
	if got := s.clientIP(req); got != "5.5.5.5" {
		t.Fatalf("clientIP = %q, want 5.5.5.5（优先 XFF）", got)
	}
}

// TestClientIPIgnoresProxyHeadersWhenDisabled 验证默认配置下不信任代理头。
func TestClientIPIgnoresProxyHeadersWhenDisabled(t *testing.T) {
	s := &Server{cfg: &config.Config{}}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	req.RemoteAddr = "10.0.0.2:1234"
	req.Header.Set("X-Real-IP", "1.2.3.4")
	if got := s.clientIP(req); got != "10.0.0.2" {
		t.Fatalf("clientIP = %q, want 10.0.0.2", got)
	}
}

// TestLoginRateLimitIgnoresSpoofedHeaders 验证轮换伪造头无法绕过登录封禁。
func TestLoginRateLimitIgnoresSpoofedHeaders(t *testing.T) {
	s := newSecurityTestServer(t)
	h := s.Router()
	login := func(i int) int {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"password":"wrong"}`))
		req.RemoteAddr = "203.0.113.10:1234"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("10.0.0.%d", i))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := 0; i < loginMaxFailures; i++ {
		if code := login(i); code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次错误密码应返回 401，得到 %d", i+1, code)
		}
	}
	if code := login(loginMaxFailures + 1); code != http.StatusTooManyRequests {
		t.Fatalf("封禁期内应返回 429，得到 %d", code)
	}
}

// TestLoginGuardCapsEntries 验证限流表不会因伪造来源无限增长。
func TestLoginGuardCapsEntries(t *testing.T) {
	g := newLoginGuard()
	for i := 0; i < loginLimiterMax+100; i++ {
		g.fail(fmt.Sprintf("10.%d.%d.%d", i/65536, (i/256)%256, i%256))
	}
	if len(g.entries) > loginLimiterMax {
		t.Fatalf("entries = %d, want <= %d", len(g.entries), loginLimiterMax)
	}
}

func TestSecurityHeaders(t *testing.T) {
	s := newSecurityTestServer(t)
	var got http.Header
	h := s.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = w.Header().Clone()
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got.Get("Content-Security-Policy") == "" {
		t.Fatal("缺少 CSP 头")
	}
	if got.Get("Strict-Transport-Security") == "" {
		t.Fatal("HTTPS 请求缺少 HSTS")
	}
}
