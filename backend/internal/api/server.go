package api

import (
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"apiunit/internal/config"
	"apiunit/internal/engine"
	"apiunit/internal/protocol"
	"apiunit/internal/scheduler"
	"apiunit/internal/secret"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

const sessionCookie = "apiunit_session"

type Server struct {
	cfg       *config.Config
	store     *store.Store
	manager   *engine.Manager
	counter   *tokens.Counter
	client    *protocol.Client
	box       *secret.Box
	started   time.Time
	login     *loginGuard
	scheduler *scheduler.Service
	calib     *calibrationManager
}

// SetScheduler 注入后台定时任务服务，供“立即执行”接口触发任务。
func (s *Server) SetScheduler(svc *scheduler.Service) { s.scheduler = svc }

func New(cfg *config.Config, st *store.Store, manager *engine.Manager, counter *tokens.Counter, client *protocol.Client, box *secret.Box) *Server {
	return &Server{cfg: cfg, store: st, manager: manager, counter: counter, client: client, box: box, started: time.Now(), login: newLoginGuard(), calib: newCalibrationManager()}
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(s.logging)
	r.Use(s.securityHeaders)

	r.Get("/api/health", s.handleHealth)
	r.Get("/api/auth/status", s.handleAuthStatus)
	r.Post("/api/auth/login", s.handleLogin)
	r.Post("/api/auth/logout", s.handleLogout)

	// 生图检测图片需要在登录校验之外提供，供第三方在线校验站点抓取。
	r.Get("/api/image-detection/images/{runId}/{file}", s.handleImageDetectionFile)

	r.Group(func(pr chi.Router) {
		pr.Use(s.authMiddleware)
		pr.Get("/api/meta", s.handleMeta)
		pr.Get("/api/settings", s.handleSettings)
		pr.Post("/api/settings/purge", s.handlePurge)
		pr.Get("/api/email/config", s.handleEmailConfigGet)
		pr.Post("/api/email/config", s.handleEmailConfigSave)
		pr.Post("/api/email/test", s.handleEmailTest)
		pr.Get("/api/schedules", s.handleSchedulesList)
		pr.Post("/api/schedules", s.handleScheduleCreate)
		pr.Put("/api/schedules/{id}", s.handleScheduleUpdate)
		pr.Delete("/api/schedules/{id}", s.handleScheduleDelete)
		pr.Post("/api/schedules/{id}/start", s.handleScheduleStart)
		pr.Post("/api/schedules/{id}/stop", s.handleScheduleStop)
		pr.Post("/api/schedules/{id}/run", s.handleScheduleRun)
		pr.Get("/api/quick-schemes", s.handleQuickSchemesList)
		pr.Post("/api/quick-schemes", s.handleQuickSchemeCreate)
		pr.Put("/api/quick-schemes/{id}", s.handleQuickSchemeUpdate)
		pr.Delete("/api/quick-schemes/{id}", s.handleQuickSchemeDelete)
		pr.Post("/api/quick-start", s.handleQuickStart)
		pr.Get("/api/authenticity/config", s.handleAuthenticityConfigGet)
		pr.Post("/api/authenticity/config", s.handleAuthenticityConfigSave)
		pr.Get("/api/image-detection/config", s.handleImageDetectionConfigGet)
		pr.Post("/api/image-detection/config", s.handleImageDetectionConfigSave)
		pr.Get("/api/authenticity/templates", s.handleAuthenticityTemplatesList)
		pr.Post("/api/authenticity/templates", s.handleAuthenticityTemplateCreate)
		pr.Get("/api/authenticity/templates/{id}", s.handleAuthenticityTemplateGet)
		pr.Post("/api/authenticity/templates/{id}/publish", s.handleAuthenticityTemplatePublish)
		pr.Post("/api/authenticity/templates/{id}/archive", s.handleAuthenticityTemplateArchive)
		pr.Post("/api/claude-signature/parse", s.handleClaudeSignatureParse)

		pr.Get("/api/targets", s.handleTargetsList)
		pr.Post("/api/targets", s.handleTargetCreate)
		pr.Put("/api/targets/{id}", s.handleTargetUpdate)
		pr.Delete("/api/targets/{id}", s.handleTargetDelete)
		pr.Post("/api/targets/test", s.handleTargetTest)
		pr.Post("/api/targets/{id}/models", s.handleTargetModels)

		pr.Get("/api/prompts", s.handlePromptsList)
		pr.Post("/api/prompts", s.handlePromptCreate)
		pr.Put("/api/prompts/{id}", s.handlePromptUpdate)
		pr.Delete("/api/prompts/{id}", s.handlePromptDelete)
		pr.Post("/api/prompts/import", s.handlePromptsImport)
		pr.Get("/api/prompts/export", s.handlePromptsExport)
		pr.Post("/api/prompts/{id}/token-reference", s.handlePromptTokenReference)
		pr.Post("/api/prompts/calibrations", s.handlePromptCalibrationStart)
		pr.Get("/api/prompts/calibrations/{id}", s.handlePromptCalibrationGet)
		pr.Post("/api/prompts/calibrations/{id}/cancel", s.handlePromptCalibrationCancel)
		pr.Post("/api/prompts/calibrations/{id}/confirm", s.handlePromptCalibrationConfirm)

		pr.Get("/api/token-families", s.handleTokenFamiliesGet)
		pr.Put("/api/token-families", s.handleTokenFamiliesSave)

		pr.Get("/api/attacks", s.handleAttacksList)
		pr.Post("/api/attacks", s.handleAttackCreate)
		pr.Put("/api/attacks/{id}", s.handleAttackUpdate)
		pr.Delete("/api/attacks/{id}", s.handleAttackDelete)
		pr.Post("/api/attacks/import", s.handleAttacksImport)
		pr.Get("/api/attacks/export", s.handleAttacksExport)
		pr.Post("/api/attacks/reset-builtin", s.handleAttacksReset)

		pr.Get("/api/prices", s.handlePricesList)
		pr.Post("/api/prices", s.handlePriceCreate)
		pr.Put("/api/prices/{id}", s.handlePriceUpdate)
		pr.Delete("/api/prices/{id}", s.handlePriceDelete)

		pr.Post("/api/tokenizers/count", s.handleTokenizerCount)
		pr.Get("/api/tokenizers/status", s.handleTokenizerStatus)
		pr.Post("/api/tokenizers/ensure", s.handleTokenizerEnsure)
		pr.Post("/api/tokenizers/reload", s.handleTokenizerReload)
		pr.Post("/api/tokenizers/reset", s.handleTokenizerReset)

		pr.Post("/api/runs", s.handleRunCreate)
		pr.Get("/api/runs", s.handleRunsList)
		pr.Get("/api/runs/{id}", s.handleRunGet)
		pr.Delete("/api/runs/{id}", s.handleRunDelete)
		pr.Post("/api/runs/{id}/stop", s.handleRunStop)
		pr.Post("/api/runs/{id}/retest", s.handleRunRetest)
		pr.Get("/api/runs/{id}/items", s.handleRunItems)
		pr.Get("/api/runs/{id}/items/{itemID}", s.handleRunItem)
		pr.Get("/api/runs/{id}/items/{itemID}/intel", s.handleRunItemIntelDownload)
		pr.Get("/api/runs/{id}/events", s.handleRunEvents)
		pr.Get("/api/runs/{id}/export", s.handleRunExport)

		pr.Get("/api/runs/{id}/snapshots", s.handleSnapshotsList)
		pr.Get("/api/snapshots", s.handleSnapshotsList)
		pr.Get("/api/snapshots/{snapshotID}", s.handleSnapshotGet)
		pr.Post("/api/diffs", s.handleDiff)
		pr.Get("/api/diffs/export", s.handleDiffExport)
	})

	r.Handle("/*", spaHandler(s.cfg.WebDir))
	return r
}

func (s *Server) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			start := time.Now()
			next.ServeHTTP(w, r)
			log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; "+
				"script-src 'self'; connect-src 'self'; font-src 'self' data:; worker-src 'self' blob:; "+
				"object-src 'none'; base-uri 'self'; frame-ancestors 'none'")
		if s.usesHTTPS(r) {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// usesHTTPS 判断当前请求是否通过 HTTPS 到达。反代场景读取 X-Forwarded-Proto，
// 也可用 COOKIE_SECURE=true 强制认为始终是 HTTPS。
func (s *Server) usesHTTPS(r *http.Request) bool {
	if s.cfg.CookieSecure || r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.cfg.AuthEnabled() || s.sessionValid(r) {
			next.ServeHTTP(w, r)
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "需要登录", "code": "auth_required"})
	})
}

func (s *Server) sessionValid(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return false
	}
	parts := strings.SplitN(c.Value, ".", 2)
	if len(parts) != 2 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	return s.box.Verify(s.sessionData(parts[0]), parts[1])
}

// sessionData 把密码摘要混入签名：修改 AUTH_PASSWORD 后旧会话立即失效。
func (s *Server) sessionData(exp string) string {
	return exp + "." + hex.EncodeToString(s.cfg.CookieSecret)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "version": s.cfg.Version, "time": time.Now().Format(time.RFC3339),
		"uptimeSec": int(time.Since(s.started).Seconds()),
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"authEnabled":   s.cfg.AuthEnabled(),
		"authenticated": !s.cfg.AuthEnabled() || s.sessionValid(r),
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.AuthEnabled() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	ip := s.clientIP(r)
	if blocked, wait := s.login.blocked(ip); blocked {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "尝试过于频繁，请稍后再试"})
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decode(r, &req, 1<<20); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Password), []byte(s.cfg.AuthPassword)) != 1 {
		s.login.fail(ip)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "密码错误"})
		return
	}
	s.login.reset(ip)
	expires := time.Now().Add(7 * 24 * time.Hour)
	exp := expires.Unix()
	value := fmt.Sprintf("%d.%s", exp, s.box.Sign(s.sessionData(strconv.FormatInt(exp, 10))))
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: value, Path: "/", HttpOnly: true,
		Secure: s.usesHTTPS(r), SameSite: http.SameSiteStrictMode,
		Expires: expires, MaxAge: 7 * 24 * 3600,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", HttpOnly: true,
		Secure: s.usesHTTPS(r), SameSite: http.SameSiteStrictMode,
		Expires: time.Unix(0, 0), MaxAge: -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// clientIP 返回真实来源 IP。只有显式开启 TRUST_PROXY_HEADERS 且直连方是
// 可信代理（本机/内网）时才读取代理头，且只取代理追加的最后一跳，
// 避免客户端伪造来源绕过登录限流。
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	if s.cfg == nil || !s.cfg.TrustProxyHeaders || !trustedProxy(host) {
		return host
	}
	// 优先使用 X-Forwarded-For 的最后一跳：它是直连的可信代理追加的地址，
	// 客户端预置的伪造值会被挤到前面。仅在没有 XFF 时才看 X-Real-IP，
	// 避免反代只处理 XFF、原样透传 X-Real-IP 时被伪造绕过。
	if v := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); v != "" {
		parts := strings.Split(v, ",")
		// 只信任最后一跳；前面可能是客户端预置的伪造值，末项非法时不要回退信任它们。
		if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
			return ip.String()
		}
	}
	if v := strings.TrimSpace(r.Header.Get("X-Real-IP")); v != "" {
		if ip := net.ParseIP(v); ip != nil {
			return ip.String()
		}
	}
	return host
}

// trustedProxy 判断直连方是否为本机或内网地址。
func trustedProxy(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	return strings.EqualFold(host, "localhost")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write json: %v", err)
	}
}

func apiError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func decode(r *http.Request, dst any, limit int64) error {
	if limit <= 0 {
		limit = 4 << 20
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("请求体解析失败: %w", err)
	}
	return nil
}

// decodeLenient ignores unknown fields (handy for import payloads).
func decodeLenient(r *http.Request, dst any, limit int64) error {
	if limit <= 0 {
		limit = 8 << 20
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("请求体解析失败: %w", err)
	}
	return nil
}

func spaHandler(webDir string) http.HandlerFunc {
	fs := http.FileServer(http.Dir(webDir))
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean("/"+r.URL.Path)), "/")
		if clean == "" || clean == "." {
			clean = "index.html"
		}
		full := filepath.Join(webDir, filepath.FromSlash(clean))
		if st, err := os.Stat(full); err == nil && !st.IsDir() {
			if strings.HasPrefix(clean, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			fs.ServeHTTP(w, r)
			return
		}
		index := filepath.Join(webDir, "index.html")
		if _, err := os.Stat(index); err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("API Unit backend is running. Frontend build not found in " + webDir + "\n"))
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, index)
	}
}
