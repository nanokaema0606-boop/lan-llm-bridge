package runner

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// State describes the lifecycle of the managed llama-server process.
type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateStopping State = "stopping"
	StateError    State = "error"
)

const (
	maxLogLines     = 200
	maxLogLineChars = 400
	loadTimeout     = 5 * time.Minute
)

// Options controls how llama-server is launched.
type Options struct {
	ModelPath       string
	Alias           string
	CtxSize         int
	GPULayers       int
	Port            int
	DisableThinking bool
	SingleSlot      bool
	MoECacheFit     bool
	EnableMTP       bool
	KVQuant         string
	PLEPath         string
	ExtraArgs       string
}

// Status is a snapshot of the runner for the console.
type Status struct {
	State           State    `json:"state"`
	EnginePath      string   `json:"engine_path"`
	EngineFound     bool     `json:"engine_found"`
	ModelPath       string   `json:"model_path"`
	ModelAlias      string   `json:"model_alias"`
	CtxSize         int      `json:"ctx_size"`
	GPULayers       int      `json:"gpu_layers"`
	Port            int      `json:"port"`
	PID             int      `json:"pid"`
	DisableThinking bool     `json:"disable_thinking"`
	SingleSlot      bool     `json:"single_slot"`
	MoECacheFit     bool     `json:"moe_cache_fit"`
	EnableMTP       bool     `json:"enable_mtp"`
	KVQuant         string   `json:"kv_quant"`
	PLEPath         string   `json:"ple_path,omitempty"`
	ExtraArgs       string   `json:"extra_args,omitempty"`
	Error           string   `json:"error,omitempty"`
	StartedAt       string   `json:"started_at,omitempty"`
	LoadSeconds     int      `json:"load_seconds"`
	Logs            []string `json:"logs"`
}

// Runner manages a single llama-server child process.
type Runner struct {
	mu         sync.Mutex
	enginePath string
	cmd        *exec.Cmd
	state      State
	opts       Options
	errMsg     string
	startedAt  time.Time
	readyAt    time.Time
	logs       []string
	exited     chan struct{}
	job        jobHandle
}

// New creates a Runner using the given llama-server executable path (may be empty).
func New(enginePath string) *Runner {
	return &Runner{
		enginePath: enginePath,
		state:      StateStopped,
		logs:       make([]string, 0, maxLogLines),
	}
}

// FindEngine locates llama-server: configured path, then runtime folders, then PATH.
func FindEngine(configured string) (string, bool) {
	name := "llama-server"
	if runtime.GOOS == "windows" {
		name = "llama-server.exe"
	}

	var candidates []string
	if c := strings.Trim(strings.TrimSpace(configured), `"`); c != "" {
		if info, err := os.Stat(c); err == nil && info.IsDir() {
			candidates = append(candidates, filepath.Join(c, name))
		} else {
			candidates = append(candidates, c)
		}
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "runtime", "llama.cpp", name),
			filepath.Join(dir, "llama.cpp", name),
			filepath.Join(dir, name),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "runtime", "llama.cpp", name))
	}

	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, true
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, true
	}
	return "", false
}

// SetEnginePath updates the llama-server path (only when not running).
func (r *Runner) SetEnginePath(p string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enginePath = p
}

// BackendURL returns the local OpenAI-compatible URL for the configured port.
func BackendURL(port int) string {
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

// Start launches llama-server with the given options.
func (r *Runner) Start(opts Options) error {
	r.mu.Lock()
	if r.state == StateStarting || r.state == StateRunning || r.state == StateStopping {
		r.mu.Unlock()
		return errors.New("已有模型正在运行，请先停止当前模型")
	}
	engine := r.enginePath
	r.mu.Unlock()

	if engine == "" {
		return errors.New("未找到 llama.cpp 推理引擎（llama-server.exe），请把它放到程序目录的 runtime\\llama.cpp 文件夹")
	}
	if _, err := os.Stat(engine); err != nil {
		return fmt.Errorf("推理引擎路径无效：%s", engine)
	}

	modelPath := filepath.Clean(strings.Trim(strings.TrimSpace(opts.ModelPath), `"`))
	if !strings.EqualFold(filepath.Ext(modelPath), ".gguf") {
		return errors.New("只能运行 .gguf 模型文件")
	}
	if info, err := os.Stat(modelPath); err != nil || info.IsDir() {
		return fmt.Errorf("找不到模型文件：%s", modelPath)
	}
	opts.ModelPath = modelPath
	if opts.CtxSize <= 0 {
		opts.CtxSize = 8192
	}
	if opts.GPULayers < 0 {
		opts.GPULayers = 99
	}
	if opts.Port <= 0 || opts.Port > 65535 {
		opts.Port = 18080
	}
	if strings.TrimSpace(opts.Alias) == "" {
		opts.Alias = "local-model"
	}

	opts.PLEPath = cleanOptionalPath(opts.PLEPath)
	if opts.PLEPath != "" {
		if info, err := os.Stat(opts.PLEPath); err != nil || info.IsDir() {
			return fmt.Errorf("找不到独立的 PLE / 分片文件：%s", opts.PLEPath)
		}
	}
	opts.KVQuant = strings.ToLower(strings.TrimSpace(opts.KVQuant))
	opts.ExtraArgs = strings.TrimSpace(opts.ExtraArgs)

	args, err := BuildArgs(opts)
	if err != nil {
		return err
	}

	// Make sure the internal port is free before launching.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", opts.Port))
	if err != nil {
		return fmt.Errorf("内部端口 %d 已被占用，请关闭占用该端口的程序或修改端口", opts.Port)
	}
	_ = ln.Close()

	cmd := exec.Command(engine, args...)
	cmd.Dir = filepath.Dir(engine)
	configureCmd(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("创建输出管道失败：%w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("创建错误输出管道失败：%w", err)
	}

	r.mu.Lock()
	r.logs = r.logs[:0]
	r.appendLogLocked(fmt.Sprintf("[bridge] 启动命令：%s %s", filepath.Base(engine), strings.Join(args, " ")))
	r.mu.Unlock()

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 llama-server 失败：%w", err)
	}

	job := attachKillOnClose(cmd)

	exited := make(chan struct{})
	r.mu.Lock()
	r.cmd = cmd
	r.opts = opts
	r.state = StateStarting
	r.errMsg = ""
	r.startedAt = time.Now()
	r.readyAt = time.Time{}
	r.exited = exited
	r.job = job
	r.mu.Unlock()

	var pipeWG sync.WaitGroup
	pipeWG.Add(2)
	go r.consume(stdout, &pipeWG)
	go r.consume(stderr, &pipeWG)

	go func() {
		waitErr := cmd.Wait()
		pipeWG.Wait()
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.cmd == cmd {
			if r.state == StateStopping {
				r.state = StateStopped
			} else {
				r.state = StateError
				msg := "llama-server 意外退出"
				if waitErr != nil {
					msg += "（" + waitErr.Error() + "）"
				}
				if hint := r.diagnoseLocked(); hint != "" {
					msg += "：" + hint
				}
				r.errMsg = msg
			}
			r.cmd = nil
			closeJob(r.job)
			r.job = 0
		}
		close(exited)
	}()

	go r.waitReady(cmd, opts.Port, exited)
	return nil
}

func (r *Runner) waitReady(cmd *exec.Cmd, port int, exited <-chan struct{}) {
	client := &http.Client{Timeout: 2 * time.Second}
	url := fmt.Sprintf("http://127.0.0.1:%d/health", port)
	deadline := time.Now().Add(loadTimeout)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-exited:
			return
		case <-ticker.C:
		}
		if time.Now().After(deadline) {
			r.mu.Lock()
			if r.cmd == cmd && r.state == StateStarting {
				r.errMsg = "模型加载超时（超过 5 分钟），请查看日志"
			}
			r.mu.Unlock()
			return
		}
		resp, err := client.Get(url)
		if err != nil {
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			r.mu.Lock()
			if r.cmd == cmd && r.state == StateStarting {
				r.state = StateRunning
				r.readyAt = time.Now()
				r.appendLogLocked(fmt.Sprintf("[bridge] 模型已就绪，用时 %.1f 秒", time.Since(r.startedAt).Seconds()))
			}
			r.mu.Unlock()
			return
		}
	}
}

func (r *Runner) consume(rd io.Reader, wg *sync.WaitGroup) {
	defer wg.Done()
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		r.mu.Lock()
		r.appendLogLocked(line)
		r.mu.Unlock()
	}
}

func (r *Runner) appendLogLocked(line string) {
	if len(line) > maxLogLineChars {
		line = line[:maxLogLineChars] + "…"
	}
	if len(r.logs) >= maxLogLines {
		copy(r.logs, r.logs[1:])
		r.logs[len(r.logs)-1] = line
		return
	}
	r.logs = append(r.logs, line)
}

// diagnoseLocked turns common llama.cpp failures into beginner-friendly hints.
func (r *Runner) diagnoseLocked() string {
	joined := strings.ToLower(strings.Join(r.logs, "\n"))
	switch {
	case strings.Contains(joined, "out of memory") || strings.Contains(joined, "failed to allocate"):
		return "显存或内存不足，请尝试开启“超大 MoE 分级缓存”和“KV 量化 (q8_0)”，或把上下文长度调小（例如 4096）后重试"
	case strings.Contains(joined, "failed to load model") || strings.Contains(joined, "error loading model"):
		return "模型文件无法加载，可能下载不完整、分片缺失或格式不受支持"
	case strings.Contains(joined, "address already in use") || strings.Contains(joined, "couldn't bind"):
		return "内部端口被占用"
	case (strings.Contains(joined, "invalid argument") || strings.Contains(joined, "unknown argument")) &&
		(strings.Contains(joined, "moe-cache-fit") || strings.Contains(joined, "spec-type") || strings.Contains(joined, "--ple")):
		return "当前内置 llama.cpp 版本较旧，不支持 MoE 分级缓存 / MTP / PLE 参数；请点击上方“一键下载官方引擎”更新，或先取消对应加速勾选项"
	case strings.Contains(joined, "draft-mtp") || (strings.Contains(joined, "mtp") && strings.Contains(joined, "error")):
		return "当前模型可能不含 MTP 多词预测头，请取消勾选“MTP 多词预测加速”后重试"
	case strings.Contains(joined, "invalid argument") || strings.Contains(joined, "unknown argument"):
		return "启动参数不被当前 llama.cpp 版本支持，请检查“自定义额外参数”或更新引擎版本"
	}
	return ""
}

// BuildArgs constructs the llama-server CLI arguments from Options.
func BuildArgs(opts Options) ([]string, error) {
	ctxSize := opts.CtxSize
	if ctxSize <= 0 {
		ctxSize = 8192
	}
	port := opts.Port
	if port <= 0 || port > 65535 {
		port = 18080
	}
	alias := strings.TrimSpace(opts.Alias)
	if alias == "" {
		alias = "local-model"
	}

	args := []string{
		"-m", opts.ModelPath,
		"--host", "127.0.0.1",
		"--port", fmt.Sprintf("%d", port),
		"-c", fmt.Sprintf("%d", ctxSize),
		"--alias", alias,
	}

	if opts.MoECacheFit {
		// Let llama-server automatically configure VRAM/RAM/SSD MoE expert cache,
		// load-mode (DirectIO/mmap), threads and batch sizes without forcing -ngl 99.
		args = append(args, "--moe-cache-fit")
	} else {
		gpuLayers := opts.GPULayers
		if gpuLayers < 0 {
			gpuLayers = 99
		}
		args = append(args, "-ngl", fmt.Sprintf("%d", gpuLayers))
	}

	kvQuant := strings.ToLower(strings.TrimSpace(opts.KVQuant))
	switch kvQuant {
	case "", "none", "f16":
		// Use llama-server default KV cache precision.
	case "q8_0", "q4_0":
		args = append(args, "-fa", "on", "-ctk", kvQuant, "-ctv", kvQuant)
	default:
		return nil, fmt.Errorf("不支持的 KV 缓存量化类型：%s（仅支持 q8_0 或 q4_0）", kvQuant)
	}

	if opts.EnableMTP {
		args = append(args, "--spec-type", "draft-mtp")
	}
	if opts.DisableThinking {
		args = append(args, "--reasoning-budget", "0")
	}
	if opts.SingleSlot {
		args = append(args, "-np", "1")
	}
	if plePath := cleanOptionalPath(opts.PLEPath); plePath != "" {
		args = append(args, "--ple", plePath)
	}
	if extra := strings.TrimSpace(opts.ExtraArgs); extra != "" {
		tokens, err := splitExtraArgs(extra)
		if err != nil {
			return nil, err
		}
		args = append(args, tokens...)
	}

	return args, nil
}

func cleanOptionalPath(raw string) string {
	trimmed := strings.Trim(strings.TrimSpace(raw), `"`)
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}

// splitExtraArgs parses shell-like quoted arguments without invoking a shell.
func splitExtraArgs(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inQuote := rune(0)
	hasToken := false

	for _, r := range s {
		switch {
		case inQuote != 0:
			if r == inQuote {
				inQuote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			inQuote = r
			hasToken = true
		case r == ' ' || r == '\t' || r == '\r' || r == '\n':
			if hasToken {
				out = append(out, cur.String())
				cur.Reset()
				hasToken = false
			}
		default:
			cur.WriteRune(r)
			hasToken = true
		}
	}
	if inQuote != 0 {
		return nil, errors.New("自定义额外参数中存在未闭合的引号")
	}
	if hasToken {
		out = append(out, cur.String())
	}
	return out, nil
}

// Stop terminates the running llama-server process.
func (r *Runner) Stop() error {
	r.mu.Lock()
	cmd := r.cmd
	exited := r.exited
	if cmd == nil || cmd.Process == nil {
		r.state = StateStopped
		r.mu.Unlock()
		return nil
	}
	r.state = StateStopping
	r.appendLogLocked("[bridge] 正在停止模型...")
	r.mu.Unlock()

	_ = cmd.Process.Kill()

	select {
	case <-exited:
	case <-time.After(8 * time.Second):
		return errors.New("停止超时，请在任务管理器中结束 llama-server.exe")
	}
	return nil
}

// StopWithContext stops the process, respecting ctx cancellation.
func (r *Runner) StopWithContext(ctx context.Context) error {
	done := make(chan error, 1)
	go func() { done <- r.Stop() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Status returns a snapshot of the current runner state.
func (r *Runner) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()

	st := Status{
		State:           r.state,
		EnginePath:      r.enginePath,
		EngineFound:     r.enginePath != "",
		ModelPath:       r.opts.ModelPath,
		ModelAlias:      r.opts.Alias,
		CtxSize:         r.opts.CtxSize,
		GPULayers:       r.opts.GPULayers,
		Port:            r.opts.Port,
		DisableThinking: r.opts.DisableThinking,
		SingleSlot:      r.opts.SingleSlot,
		MoECacheFit:     r.opts.MoECacheFit,
		EnableMTP:       r.opts.EnableMTP,
		KVQuant:         r.opts.KVQuant,
		PLEPath:         r.opts.PLEPath,
		ExtraArgs:       r.opts.ExtraArgs,
		Error:           r.errMsg,
		Logs:            append([]string(nil), r.logs...),
	}
	if r.cmd != nil && r.cmd.Process != nil {
		st.PID = r.cmd.Process.Pid
	}
	if !r.startedAt.IsZero() {
		st.StartedAt = r.startedAt.Format("15:04:05")
		end := time.Now()
		if !r.readyAt.IsZero() {
			end = r.readyAt
		}
		if r.state == StateStarting || r.state == StateRunning {
			st.LoadSeconds = int(end.Sub(r.startedAt).Seconds())
		}
	}
	if st.Logs == nil {
		st.Logs = []string{}
	}
	return st
}
