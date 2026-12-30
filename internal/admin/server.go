package admin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/config"
	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/models"
	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/netutil"
	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/proxy"
	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/runner"
	"github.com/nanokaema0606-boop/lan-llm-bridge/web"
)

// Server exposes the localhost-only management console and API.
type Server struct {
	store     *config.Store
	gateway   *proxy.Gateway
	tokens    *proxy.PairTokenManager
	runner    *runner.Runner
	installer *runner.Installer
	gpuInfo   runner.GPUInfo
	httpSrv   *http.Server
	listen    string
}

// NewServer creates a new Admin Server.
func NewServer(store *config.Store, gateway *proxy.Gateway, tokens *proxy.PairTokenManager, modelRunner *runner.Runner) *Server {
	return &Server{
		store:     store,
		gateway:   gateway,
		tokens:    tokens,
		runner:    modelRunner,
		installer: runner.NewInstaller(runner.DefaultRuntimeDir()),
		gpuInfo:   runner.DetectGPU(),
	}
}

// Handler returns the HTTP handler protected by a strict loopback-only middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleConsole)
	mux.HandleFunc("GET /admin/api/status", s.handleStatus)
	mux.HandleFunc("POST /admin/api/config", s.handleSaveConfig)
	mux.HandleFunc("POST /admin/api/regenerate-key", s.handleRegenerateKey)
	mux.HandleFunc("GET /admin/api/qr", s.handleQR)
	mux.HandleFunc("GET /admin/api/scan-models", s.handleScanModels)
	mux.HandleFunc("POST /admin/api/model-paths", s.handleAddModelPath)
	mux.HandleFunc("DELETE /admin/api/model-paths", s.handleRemoveModelPath)
	mux.HandleFunc("POST /admin/api/import-ollama", s.handleImportOllama)
	mux.HandleFunc("GET /admin/api/runner/status", s.handleRunnerStatus)
	mux.HandleFunc("POST /admin/api/runner/start", s.handleRunnerStart)
	mux.HandleFunc("POST /admin/api/runner/stop", s.handleRunnerStop)
	mux.HandleFunc("GET /admin/api/runner/install/status", s.handleInstallStatus)
	mux.HandleFunc("POST /admin/api/runner/install/start", s.handleInstallStart)
	mux.HandleFunc("POST /admin/api/runner/install/cancel", s.handleInstallCancel)
	mux.HandleFunc("POST /admin/api/runner/open-dir", s.handleOpenRuntimeDir)
	mux.HandleFunc("POST /admin/api/dialog/browse-folder", s.handleBrowseFolder)
	mux.HandleFunc("GET /admin/api/logs", s.handleLogs)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !netutil.IsLoopback(r.RemoteAddr) {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "管理控制台仅允许本机访问",
			})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// Start binds the admin console strictly to 127.0.0.1:<AdminPort>.
func (s *Server) Start() error {
	cfg := s.store.Get()
	addr := fmt.Sprintf("127.0.0.1:%d", cfg.AdminPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("admin console listen on %s: %w", addr, err)
	}
	s.listen = addr
	s.httpSrv = &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if serveErr := s.httpSrv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			_ = serveErr
		}
	}()
	return nil
}

// Stop gracefully stops the admin server.
func (s *Server) Stop(ctx context.Context) error {
	if s.httpSrv == nil {
		return nil
	}
	return s.httpSrv.Shutdown(ctx)
}

// ListenAddr returns the bound localhost address.
func (s *Server) ListenAddr() string {
	return s.listen
}

func (s *Server) handleConsole(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(web.ConsoleHTML))
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.Get()
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	backend := models.FetchOnlineModels(ctx, cfg.BackendURL, cfg.BackendAPIKey)
	ifaces := netutil.DetectLANIPs()

	writeJSON(w, http.StatusOK, map[string]any{
		"config":         cfg,
		"lan_ips":        ifaces,
		"backend":        backend,
		"runner":         s.runnerStatus(cfg),
		"gpu":            s.gpuInfo,
		"install":        s.installer.Status(),
		"gateway_listen": s.gateway.ListenAddr(),
		"admin_listen":   s.listen,
		"log_count":      len(s.gateway.Logs()),
	})
}

func (s *Server) handleSaveConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BackendType    string `json:"backend_type"`
		BackendURL     string `json:"backend_url"`
		BackendAPIKey  string `json:"backend_api_key"`
		ModelOverride  string `json:"model_override"`
		GatewayPort    int    `json:"gateway_port"`
		LANEnabled     bool   `json:"lan_enabled"`
		AllowTailscale bool   `json:"allow_tailscale"`
		SelectedLANIP  string `json:"selected_lan_ip"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式无效"})
		return
	}

	rawURL := strings.TrimRight(strings.TrimSpace(req.BackendURL), "/")
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "后端地址必须是有效的 http:// 或 https:// URL"})
		return
	}
	if req.GatewayPort <= 0 || req.GatewayPort > 65535 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "端口号必须在 1 到 65535 之间"})
		return
	}
	if req.GatewayPort == s.store.Get().AdminPort {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "API 端口不能与控制台端口相同"})
		return
	}

	backendType := strings.TrimSpace(req.BackendType)
	if backendType == "" {
		backendType = "custom"
	}

	prev := s.store.Get()
	updated, err := s.store.Update(func(cfg *config.Config) error {
		cfg.BackendType = backendType
		cfg.BackendURL = rawURL
		cfg.BackendAPIKey = strings.TrimSpace(req.BackendAPIKey)
		cfg.ModelOverride = strings.TrimSpace(req.ModelOverride)
		cfg.GatewayPort = req.GatewayPort
		cfg.LANEnabled = req.LANEnabled
		cfg.AllowTailscale = req.AllowTailscale
		cfg.SelectedLANIP = strings.TrimSpace(req.SelectedLANIP)
		return nil
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存配置失败：" + err.Error()})
		return
	}

	if err := s.gateway.Reload(); err != nil {
		// Roll back port/LAN flags if binding the new address failed.
		_, _ = s.store.Update(func(cfg *config.Config) error {
			cfg.GatewayPort = prev.GatewayPort
			cfg.LANEnabled = prev.LANEnabled
			return nil
		})
		writeJSON(w, http.StatusConflict, map[string]string{"error": "切换网关监听失败（可能端口已被占用）：" + err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"config": updated})
}

func (s *Server) handleRegenerateKey(w http.ResponseWriter, _ *http.Request) {
	key, err := s.store.RegenerateKey()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "生成新密钥失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"api_key": key})
}

func (s *Server) handleQR(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.Get()
	ifaces := netutil.DetectLANIPs()
	reqIP := strings.TrimSpace(r.URL.Query().Get("ip"))
	ip := netutil.PickBestLANIP(ifaces, firstNonEmpty(reqIP, cfg.SelectedLANIP))
	force := r.URL.Query().Get("refresh") == "1"

	if reqIP != "" && reqIP != cfg.SelectedLANIP {
		_, _ = s.store.Update(func(c *config.Config) error {
			c.SelectedLANIP = ip
			return nil
		})
	}

	token, expires, err := s.tokens.GetOrCreate(force)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "生成配对令牌失败"})
		return
	}

	setupURL := fmt.Sprintf("http://%s:%d/setup?t=%s", ip, cfg.GatewayPort, token)
	apiURL := fmt.Sprintf("http://%s:%d/v1", ip, cfg.GatewayPort)

	png, err := qrcode.Encode(setupURL, qrcode.Medium, 256)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "生成二维码失败"})
		return
	}
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)

	expiresIn := int(time.Until(expires).Seconds())
	if expiresIn < 0 {
		expiresIn = 0
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ip":             ip,
		"setup_url":      setupURL,
		"api_url":        apiURL,
		"qr_data_url":    dataURL,
		"expires_in_sec": expiresIn,
	})
}

func (s *Server) handleScanModels(w http.ResponseWriter, _ *http.Request) {
	cfg := s.store.Get()
	res := models.ScanPaths(cfg.ModelPaths)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAddModelPath(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式无效"})
		return
	}
	p := strings.Trim(strings.TrimSpace(req.Path), `"`)
	if p == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "路径不能为空"})
		return
	}
	clean := filepath.Clean(p)
	_, statErr := os.Stat(clean)
	exists := statErr == nil

	updated, err := s.store.Update(func(cfg *config.Config) error {
		for _, cur := range cfg.ModelPaths {
			if strings.EqualFold(filepath.Clean(cur), clean) {
				return nil
			}
		}
		cfg.ModelPaths = append(cfg.ModelPaths, clean)
		return nil
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存路径失败：" + err.Error()})
		return
	}

	scan := models.ScanPaths(updated.ModelPaths)
	writeJSON(w, http.StatusOK, map[string]any{
		"exists": exists,
		"scan":   scan,
	})
}

func (s *Server) handleRemoveModelPath(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式无效"})
		return
	}
	target := filepath.Clean(strings.Trim(strings.TrimSpace(req.Path), `"`))
	updated, err := s.store.Update(func(cfg *config.Config) error {
		next := make([]string, 0, len(cfg.ModelPaths))
		for _, cur := range cfg.ModelPaths {
			if strings.EqualFold(filepath.Clean(cur), target) {
				continue
			}
			next = append(next, cur)
		}
		cfg.ModelPaths = next
		return nil
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "移除路径失败：" + err.Error()})
		return
	}

	scan := models.ScanPaths(updated.ModelPaths)
	writeJSON(w, http.StatusOK, map[string]any{
		"scan": scan,
	})
}

func (s *Server) handleImportOllama(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ModelName string `json:"model_name"`
		Path      string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式无效"})
		return
	}
	cfg := s.store.Get()
	result := models.ImportGGUFToOllama(r.Context(), cfg.BackendURL, req.ModelName, req.Path)
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleLogs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"logs": s.gateway.Logs(),
	})
}

func (s *Server) runnerStatus(cfg config.Config) runner.Status {
	if s.runner == nil {
		return runner.Status{State: runner.StateStopped, Logs: []string{}}
	}
	st := s.runner.Status()
	if st.State == runner.StateStopped && !st.EngineFound {
		if p, ok := runner.FindEngine(cfg.EnginePath); ok {
			s.runner.SetEnginePath(p)
			st = s.runner.Status()
		}
	}
	return st
}

func (s *Server) handleRunnerStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.runnerStatus(s.store.Get()))
}

func (s *Server) handleRunnerStart(w http.ResponseWriter, r *http.Request) {
	if s.runner == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "内置推理引擎未初始化"})
		return
	}
	var req struct {
		ModelPath       string `json:"model_path"`
		Alias           string `json:"alias"`
		CtxSize         int    `json:"ctx_size"`
		GPULayers       *int   `json:"gpu_layers"`
		DisableThinking bool   `json:"disable_thinking"`
		SingleSlot      bool   `json:"single_slot"`
		MoECacheFit     bool   `json:"moe_cache_fit"`
		EnableMTP       bool   `json:"enable_mtp"`
		KVQuant         string `json:"kv_quant"`
		PLEPath         string `json:"ple_path"`
		ExtraArgs       string `json:"extra_args"`
		AutoStart       bool   `json:"auto_start"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式无效"})
		return
	}

	modelPath := filepath.Clean(strings.Trim(strings.TrimSpace(req.ModelPath), `"`))
	if modelPath == "" || modelPath == "." {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请提供有效的 .gguf 模型文件路径"})
		return
	}

	cfg := s.store.Get()
	if engine, ok := runner.FindEngine(cfg.EnginePath); ok {
		s.runner.SetEnginePath(engine)
	}

	alias := strings.TrimSpace(req.Alias)
	if alias == "" {
		alias = models.SuggestAlias(filepath.Base(modelPath))
	}
	ctxSize := req.CtxSize
	if ctxSize <= 0 {
		ctxSize = config.DefaultCtxSize
	}
	gpuLayers := config.DefaultGPULayers
	if req.GPULayers != nil && *req.GPULayers >= 0 {
		gpuLayers = *req.GPULayers
	}
	port := cfg.RunnerPort
	if port <= 0 || port > 65535 {
		port = config.DefaultRunnerPort
	}
	kvQuant := strings.ToLower(strings.TrimSpace(req.KVQuant))
	plePath := strings.Trim(strings.TrimSpace(req.PLEPath), `"`)
	extraArgs := strings.TrimSpace(req.ExtraArgs)

	err := s.runner.Start(runner.Options{
		ModelPath:       modelPath,
		Alias:           alias,
		CtxSize:         ctxSize,
		GPULayers:       gpuLayers,
		Port:            port,
		DisableThinking: req.DisableThinking,
		SingleSlot:      req.SingleSlot,
		MoECacheFit:     req.MoECacheFit,
		EnableMTP:       req.EnableMTP,
		KVQuant:         kvQuant,
		PLEPath:         plePath,
		ExtraArgs:       extraArgs,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	_, _ = s.store.Update(func(c *config.Config) error {
		c.BackendType = "llamacpp"
		c.BackendURL = runner.BackendURL(port)
		c.RunnerPort = port
		c.AutoStartCtx = ctxSize
		c.AutoStartGPULayers = gpuLayers
		c.AutoStartDisableThinking = req.DisableThinking
		c.AutoStartSingleSlot = req.SingleSlot
		c.AutoStartMoECacheFit = req.MoECacheFit
		c.AutoStartEnableMTP = req.EnableMTP
		c.AutoStartKVQuant = kvQuant
		c.AutoStartPLEPath = plePath
		c.AutoStartExtraArgs = extraArgs
		if req.AutoStart {
			c.AutoStartModel = modelPath
			c.AutoStartAlias = alias
		} else if strings.EqualFold(filepath.Clean(c.AutoStartModel), modelPath) {
			c.AutoStartModel = ""
			c.AutoStartAlias = ""
		}
		return nil
	})

	writeJSON(w, http.StatusOK, s.runner.Status())
}

func (s *Server) handleRunnerStop(w http.ResponseWriter, _ *http.Request) {
	if s.runner == nil {
		writeJSON(w, http.StatusOK, runner.Status{State: runner.StateStopped, Logs: []string{}})
		return
	}
	if err := s.runner.Stop(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.runner.Status())
}

func (s *Server) handleInstallStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"gpu":      s.gpuInfo,
		"progress": s.installer.Status(),
		"runner":   s.runnerStatus(s.store.Get()),
	})
}

func (s *Server) handleInstallStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Variant      string `json:"variant"`
		MirrorPrefix string `json:"mirror_prefix"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式无效"})
		return
	}

	if s.runner != nil {
		st := s.runner.Status()
		if st.State == runner.StateRunning || st.State == runner.StateStarting {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "当前有模型正在运行，请先点击“停止模型”再更换或重装引擎"})
			return
		}
	}

	err := s.installer.Start(req.Variant, req.MirrorPrefix, func(engineExe string) {
		if s.runner != nil {
			s.runner.SetEnginePath(engineExe)
		}
		_, _ = s.store.Update(func(c *config.Config) error {
			if c.BackendType == "" || c.BackendType == "ollama" {
				c.BackendType = "llamacpp"
				port := c.RunnerPort
				if port <= 0 {
					port = config.DefaultRunnerPort
				}
				c.BackendURL = runner.BackendURL(port)
			}
			return nil
		})
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"progress": s.installer.Status(),
	})
}

func (s *Server) handleInstallCancel(w http.ResponseWriter, _ *http.Request) {
	s.installer.Cancel()
	writeJSON(w, http.StatusOK, map[string]any{
		"progress": s.installer.Status(),
	})
}

func (s *Server) handleOpenRuntimeDir(w http.ResponseWriter, _ *http.Request) {
	dir := s.installer.TargetDir()
	if err := openFolder(dir); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "打开目录失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"dir": dir})
}

func (s *Server) handleBrowseFolder(w http.ResponseWriter, r *http.Request) {
	selected, cancelled, err := browseFolder(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":      selected,
		"cancelled": cancelled,
	})
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
