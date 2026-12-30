package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	DefaultBackendType = "ollama"
	DefaultBackendURL  = "http://127.0.0.1:11434"
	DefaultGatewayPort = 8787
	DefaultAdminPort   = 8788
	DefaultRunnerPort  = 18080
	DefaultCtxSize     = 8192
	DefaultGPULayers   = 99
)

// Config holds persistent application configuration.
type Config struct {
	APIKey                   string   `json:"api_key"`
	BackendType              string   `json:"backend_type"`
	BackendURL               string   `json:"backend_url"`
	BackendAPIKey            string   `json:"backend_api_key,omitempty"`
	ModelOverride            string   `json:"model_override,omitempty"`
	GatewayPort              int      `json:"gateway_port"`
	AdminPort                int      `json:"admin_port"`
	LANEnabled               bool     `json:"lan_enabled"`
	AllowTailscale           bool     `json:"allow_tailscale"`
	ModelPaths               []string `json:"model_paths"`
	SelectedLANIP            string   `json:"selected_lan_ip,omitempty"`
	EnginePath               string   `json:"engine_path,omitempty"`
	RunnerPort               int      `json:"runner_port"`
	AutoStartModel           string   `json:"auto_start_model,omitempty"`
	AutoStartAlias           string   `json:"auto_start_alias,omitempty"`
	AutoStartCtx             int      `json:"auto_start_ctx"`
	AutoStartGPULayers       int      `json:"auto_start_gpu_layers"`
	AutoStartDisableThinking bool     `json:"auto_start_disable_thinking"`
	AutoStartSingleSlot      bool     `json:"auto_start_single_slot,omitempty"`
	AutoStartMoECacheFit     bool     `json:"auto_start_moe_cache_fit,omitempty"`
	AutoStartEnableMTP       bool     `json:"auto_start_enable_mtp,omitempty"`
	AutoStartKVQuant         string   `json:"auto_start_kv_quant,omitempty"`
	AutoStartPLEPath         string   `json:"auto_start_ple_path,omitempty"`
	AutoStartExtraArgs       string   `json:"auto_start_extra_args,omitempty"`
}

// Store provides thread-safe access and atomic persistence for Config.
type Store struct {
	mu   sync.RWMutex
	path string
	cfg  Config
}

// GenerateAPIKey creates a random OpenAI-style LAN API key.
func GenerateAPIKey() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate random api key: %w", err)
	}
	return "sk-lan-" + hex.EncodeToString(b), nil
}

// Default creates a default Config with a newly generated API key.
func Default() (Config, error) {
	key, err := GenerateAPIKey()
	if err != nil {
		return Config{}, err
	}

	modelPaths := detectDefaultModelPaths()

	backendType := DefaultBackendType
	backendURL := DefaultBackendURL
	if hasBundledLlamaServer() {
		backendType = "llamacpp"
		backendURL = fmt.Sprintf("http://127.0.0.1:%d", DefaultRunnerPort)
	}

	return Config{
		APIKey:             key,
		BackendType:        backendType,
		BackendURL:         backendURL,
		GatewayPort:        DefaultGatewayPort,
		AdminPort:          DefaultAdminPort,
		LANEnabled:         true,
		AllowTailscale:     false,
		ModelPaths:         modelPaths,
		RunnerPort:         DefaultRunnerPort,
		AutoStartCtx:       DefaultCtxSize,
		AutoStartGPULayers: DefaultGPULayers,
	}, nil
}

func detectDefaultModelPaths() []string {
	var candidates []string
	candidates = append(candidates, `D:\models`)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, "models"),
			filepath.Join(home, ".cache", "lm-studio", "models"),
			filepath.Join(home, ".lmstudio", "models"),
		)
	}
	seen := make(map[string]struct{})
	out := []string{}
	for _, c := range candidates {
		clean := filepath.Clean(c)
		key := strings.ToLower(clean)
		if _, dup := seen[key]; dup {
			continue
		}
		if info, err := os.Stat(clean); err == nil && info.IsDir() {
			seen[key] = struct{}{}
			out = append(out, clean)
		}
	}
	return out
}

func hasBundledLlamaServer() bool {
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "runtime", "llama.cpp", "llama-server.exe"),
			filepath.Join(dir, "runtime", "llama.cpp", "llama-server"),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, "runtime", "llama.cpp", "llama-server.exe"),
			filepath.Join(wd, "runtime", "llama.cpp", "llama-server"),
		)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// LoadOrCreate loads Config from path or creates and persists a new default one.
func LoadOrCreate(path string) (*Store, bool, error) {
	cleanPath := filepath.Clean(path)
	data, err := os.ReadFile(cleanPath)
	if errors.Is(err, os.ErrNotExist) {
		cfg, genErr := Default()
		if genErr != nil {
			return nil, false, genErr
		}
		s := &Store{path: cleanPath, cfg: cfg}
		if saveErr := s.Save(); saveErr != nil {
			return nil, false, saveErr
		}
		return s, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read config %s: %w", cleanPath, err)
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, false, fmt.Errorf("parse config %s: %w", cleanPath, err)
	}

	changed := false
	if strings.TrimSpace(cfg.APIKey) == "" {
		key, genErr := GenerateAPIKey()
		if genErr != nil {
			return nil, false, genErr
		}
		cfg.APIKey = key
		changed = true
	}
	if strings.TrimSpace(cfg.BackendType) == "" {
		cfg.BackendType = DefaultBackendType
		changed = true
	}
	if strings.TrimSpace(cfg.BackendURL) == "" {
		cfg.BackendURL = DefaultBackendURL
		changed = true
	} else {
		trimmed := strings.TrimRight(strings.TrimSpace(cfg.BackendURL), "/")
		if trimmed != cfg.BackendURL {
			cfg.BackendURL = trimmed
			changed = true
		}
	}
	if cfg.GatewayPort <= 0 || cfg.GatewayPort > 65535 {
		cfg.GatewayPort = DefaultGatewayPort
		changed = true
	}
	if cfg.AdminPort <= 0 || cfg.AdminPort > 65535 {
		cfg.AdminPort = DefaultAdminPort
		changed = true
	}
	if cfg.ModelPaths == nil {
		cfg.ModelPaths = []string{}
		changed = true
	}
	if cfg.RunnerPort <= 0 || cfg.RunnerPort > 65535 {
		cfg.RunnerPort = DefaultRunnerPort
		changed = true
	}
	if cfg.AutoStartCtx <= 0 {
		cfg.AutoStartCtx = DefaultCtxSize
		changed = true
	}
	if cfg.AutoStartGPULayers < 0 {
		cfg.AutoStartGPULayers = DefaultGPULayers
		changed = true
	}

	s := &Store{path: cleanPath, cfg: cfg}
	if changed {
		if err := s.Save(); err != nil {
			return nil, false, err
		}
	}
	return s, false, nil
}

// Path returns the config file path.
func (s *Store) Path() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.path
}

// Get returns a deep copy of the current config.
func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := s.cfg
	if s.cfg.ModelPaths != nil {
		cp.ModelPaths = append([]string(nil), s.cfg.ModelPaths...)
	}
	return cp
}

// Update mutates the config safely and persists it atomically.
func (s *Store) Update(fn func(cfg *Config) error) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	candidate := s.cfg
	if s.cfg.ModelPaths != nil {
		candidate.ModelPaths = append([]string(nil), s.cfg.ModelPaths...)
	}
	if err := fn(&candidate); err != nil {
		return Config{}, err
	}
	if candidate.ModelPaths == nil {
		candidate.ModelPaths = []string{}
	}
	if err := writeAtomicJSON(s.path, candidate); err != nil {
		return Config{}, err
	}
	s.cfg = candidate

	cp := s.cfg
	cp.ModelPaths = append([]string(nil), s.cfg.ModelPaths...)
	return cp, nil
}

// RegenerateKey replaces the API key with a new random key and saves it.
func (s *Store) RegenerateKey() (string, error) {
	key, err := GenerateAPIKey()
	if err != nil {
		return "", err
	}
	_, err = s.Update(func(cfg *Config) error {
		cfg.APIKey = key
		return nil
	})
	if err != nil {
		return "", err
	}
	return key, nil
}

// Save writes the current config atomically to disk.
func (s *Store) Save() error {
	s.mu.RLock()
	path := s.path
	cfg := s.cfg
	if s.cfg.ModelPaths != nil {
		cfg.ModelPaths = append([]string(nil), s.cfg.ModelPaths...)
	}
	s.mu.RUnlock()
	return writeAtomicJSON(path, cfg)
}

func writeAtomicJSON(path string, v any) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("create config dir: %w", err)
		}
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Chmod(0600); err != nil {
		// On Windows chmod may only toggle read-only; ignore errors after best-effort.
		_ = err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return fmt.Errorf("replace config %s: %w", path, err)
	}
	return nil
}
