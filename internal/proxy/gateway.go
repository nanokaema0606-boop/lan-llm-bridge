package proxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/config"
	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/models"
	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/netutil"
	"github.com/nanokaema0606-boop/lan-llm-bridge/web"
)

const (
	pairTokenTTL = 10 * time.Minute
	maxLogCount  = 100
)

// RequestLog records a single proxied /v1/* request for the console view.
type RequestLog struct {
	Timestamp string `json:"timestamp"`
	ClientIP  string `json:"client_ip"`
	Method    string `json:"method"`
	Path      string `json:"path"`
	Status    int    `json:"status"`
	LatencyMS int64  `json:"latency_ms"`
}

// PairTokenManager issues and validates temporary QR setup tokens.
type PairTokenManager struct {
	mu      sync.Mutex
	token   string
	expires time.Time
}

// GetOrCreate returns the active pairing token or generates a new one.
func (m *PairTokenManager) GetOrCreate(forceNew bool) (string, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !forceNew && m.token != "" && time.Now().Add(30*time.Second).Before(m.expires) {
		return m.token, m.expires, nil
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	m.token = hex.EncodeToString(raw)
	m.expires = time.Now().Add(pairTokenTTL)
	return m.token, m.expires, nil
}

// Validate checks a pairing token in constant time and verifies it has not expired.
func (m *PairTokenManager) Validate(candidate string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.token == "" || candidate == "" || time.Now().After(m.expires) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(m.token), []byte(candidate)) == 1
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Flush() {
	if fl, ok := r.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

// Unwrap exposes the underlying ResponseWriter so net/http (e.g. WebSocket upgrade
// via ReverseProxy and ResponseController) can access Hijacker and Flusher directly.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

type setupPageData struct {
	APIURL      string
	APIKey      string
	Models      []string
	BackendUp   bool
	BackendHint string
	Host        string
}

// Gateway serves the LAN-only OpenAI-compatible reverse proxy and mobile setup page.
type Gateway struct {
	store     *config.Store
	tokens    *PairTokenManager
	setupTmpl *template.Template
	proxy     *httputil.ReverseProxy

	mu       sync.RWMutex
	server   *http.Server
	listener net.Listener
	listen   string
	logs     []RequestLog
}

// NewGateway constructs a new Gateway instance.
func NewGateway(store *config.Store, tokens *PairTokenManager) (*Gateway, error) {
	tmpl, err := template.New("setup").Parse(web.SetupHTML)
	if err != nil {
		return nil, fmt.Errorf("parse setup template: %w", err)
	}
	g := &Gateway{
		store:  store,
		tokens: tokens,
		setupTmpl: tmpl,
		logs:   make([]RequestLog, 0, maxLogCount),
	}

	g.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			cfg := g.store.Get()
			target, parseErr := url.Parse(strings.TrimRight(cfg.BackendURL, "/"))
			if parseErr != nil || target.Scheme == "" || target.Host == "" {
				target, _ = url.Parse(config.DefaultBackendURL)
			}
			pr.SetURL(target)
			pr.Out.Host = target.Host

			// Strip caller gateway auth before forwarding upstream.
			hadXAPIKey := pr.In.Header.Get("x-api-key") != "" || pr.In.Header.Get("X-Api-Key") != ""
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("X-Api-Key")
			pr.Out.Header.Del("x-api-key")
			if cfg.BackendAPIKey != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+cfg.BackendAPIKey)
				if hadXAPIKey {
					pr.Out.Header.Set("x-api-key", cfg.BackendAPIKey)
				}
			}
		},
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Set("X-Accel-Buffering", "no")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeJSONError(w, http.StatusBadGateway,
				"无法连接到本地模型服务，请确认 Ollama / LM Studio / Strata / llama.cpp 已启动（详情："+err.Error()+"）",
				"bad_gateway")
		},
	}

	return g, nil
}

// Handler builds the full middleware + routing handler.
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", g.handleHealth)
	mux.HandleFunc("GET /setup", g.handleSetup)
	mux.HandleFunc("/v1/", g.handleProxy)

	return g.lanMiddleware(g.corsMiddleware(mux))
}

// Start begins listening according to the current config.
func (g *Gateway) Start() error {
	cfg := g.store.Get()
	host := "127.0.0.1"
	if cfg.LANEnabled {
		host = "0.0.0.0"
	}
	addr := fmt.Sprintf("%s:%d", host, cfg.GatewayPort)

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("gateway listen on %s: %w", addr, err)
	}

	srv := &http.Server{
		Handler:           g.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	g.mu.Lock()
	g.server = srv
	g.listener = ln
	g.listen = addr
	g.mu.Unlock()

	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			_ = serveErr
		}
	}()
	return nil
}

// Stop gracefully shuts down the gateway server.
func (g *Gateway) Stop(ctx context.Context) error {
	g.mu.Lock()
	srv := g.server
	g.server = nil
	g.listener = nil
	g.listen = ""
	g.mu.Unlock()

	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

// Reload restarts the gateway listener if bind address or port changed.
func (g *Gateway) Reload() error {
	cfg := g.store.Get()
	wantHost := "127.0.0.1"
	if cfg.LANEnabled {
		wantHost = "0.0.0.0"
	}
	wantAddr := fmt.Sprintf("%s:%d", wantHost, cfg.GatewayPort)

	g.mu.RLock()
	curAddr := g.listen
	g.mu.RUnlock()

	if curAddr == wantAddr {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = g.Stop(ctx)
	return g.Start()
}

// ListenAddr returns the current bind address (e.g. "0.0.0.0:8787").
func (g *Gateway) ListenAddr() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.listen
}

// Logs returns a copy of recent requests, newest first.
func (g *Gateway) Logs() []RequestLog {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]RequestLog, len(g.logs))
	for i := range g.logs {
		out[i] = g.logs[len(g.logs)-1-i]
	}
	return out
}

func (g *Gateway) recordLog(entry RequestLog) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.logs) >= maxLogCount {
		copy(g.logs, g.logs[1:])
		g.logs[len(g.logs)-1] = entry
		return
	}
	g.logs = append(g.logs, entry)
}

func (g *Gateway) lanMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := g.store.Get()
		if !netutil.IsAllowedLAN(r.RemoteAddr, cfg.LANEnabled, cfg.AllowTailscale) {
			writeJSONError(w, http.StatusForbidden,
				"仅允许局域网设备访问此接口（如需远程访问，请在电脑控制台开启 Tailscale 白名单）",
				"forbidden")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g *Gateway) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Api-Key, anthropic-version, anthropic-beta")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g *Gateway) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":  "ok",
		"service": "lan-llm-bridge",
	})
}

func (g *Gateway) handleSetup(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("t")
	if !g.tokens.Validate(token) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>链接已失效</title><style>body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:#f4f6fb;color:#1e293b;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0;padding:20px}.card{background:#fff;border-radius:16px;padding:28px;max-width:420px;box-shadow:0 8px 30px rgba(15,23,42,.08);text-align:center}h1{font-size:20px;margin:0 0 12px}p{font-size:14px;line-height:1.6;color:#475569;margin:0}</style></head><body><div class="card"><h1>二维码链接已失效或无效</h1><p>为了保护你的本地模型安全，手机配置链接每 10 分钟过期。<br>请回到电脑上的控制台，点击“刷新二维码”后重新扫码。</p></div></body></html>`)
		return
	}

	cfg := g.store.Get()
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	status := models.FetchOnlineModels(ctx, cfg.BackendURL, cfg.BackendAPIKey)
	cancel()

	host := r.Host
	if host == "" {
		host = fmt.Sprintf("127.0.0.1:%d", cfg.GatewayPort)
	}
	hint := ""
	if !status.Online {
		hint = status.Error
	}

	data := setupPageData{
		APIURL:      "http://" + host + "/v1",
		APIKey:      cfg.APIKey,
		Models:      status.Models,
		BackendUp:   status.Online,
		BackendHint: hint,
		Host:        host,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := g.setupTmpl.Execute(w, data); err != nil {
		http.Error(w, "render setup page failed", http.StatusInternalServerError)
	}
}

func (g *Gateway) handleProxy(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	clientIP := r.RemoteAddr
	if h, _, err := net.SplitHostPort(clientIP); err == nil {
		clientIP = h
	}
	defer func() {
		g.recordLog(RequestLog{
			Timestamp: time.Now().Format("15:04:05"),
			ClientIP:  clientIP,
			Method:    r.Method,
			Path:      r.URL.Path,
			Status:    rec.status,
			LatencyMS: time.Since(start).Milliseconds(),
		})
	}()

	cfg := g.store.Get()
	provided := extractAPIKey(r)
	if provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(cfg.APIKey)) != 1 {
		writeJSONError(rec, http.StatusUnauthorized, "Invalid API key", "authentication_error")
		return
	}

	if override := strings.TrimSpace(cfg.ModelOverride); override != "" {
		rewriteRequestModel(r, override)
	}

	g.proxy.ServeHTTP(rec, r)
}

const maxModelRewriteBody = 32 << 20 // 32 MiB

func isModelRewritePath(p string) bool {
	switch p {
	case "/v1/chat/completions", "/v1/completions", "/v1/responses", "/v1/messages":
		return true
	default:
		return false
	}
}

// rewriteRequestModel replaces the top-level JSON "model" field with override on
// inference POST routes. On oversized or non-JSON payloads, it restores the original body untouched.
func rewriteRequestModel(r *http.Request, override string) {
	if r.Method != http.MethodPost || r.Body == nil || !isModelRewritePath(r.URL.Path) {
		return
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if ct != "" && !strings.Contains(ct, "application/json") {
		return
	}

	origBody := r.Body
	limited := io.LimitReader(origBody, maxModelRewriteBody+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), origBody))
		return
	}
	if int64(len(raw)) > maxModelRewriteBody {
		// Too large to rewrite in memory; stream the full original body unchanged.
		r.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.MultiReader(bytes.NewReader(raw), origBody),
			Closer: origBody,
		}
		return
	}
	_ = origBody.Close()

	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return
	}

	encodedModel, err := json.Marshal(override)
	if err != nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return
	}
	payload["model"] = json.RawMessage(encodedModel)

	updated, err := json.Marshal(payload)
	if err != nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return
	}

	r.Body = io.NopCloser(bytes.NewReader(updated))
	r.ContentLength = int64(len(updated))
	r.Header.Set("Content-Length", fmt.Sprintf("%d", len(updated)))
	r.TransferEncoding = nil
}

func extractAPIKey(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if key := strings.TrimSpace(r.Header.Get("x-api-key")); key != "" {
		return key
	}
	return ""
}

func writeJSONError(w http.ResponseWriter, status int, message, errType string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"message": message,
			"type":    errType,
		},
	})
}
