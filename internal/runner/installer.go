package runner

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	LlamaReleasesPage   = "https://github.com/ggml-org/llama.cpp/releases"
	LlamaExpandedAssets = "https://github.com/ggml-org/llama.cpp/releases/expanded_assets/"
	GitHubDownloadBase  = "https://github.com"
)

var (
	reBuildTag   = regexp.MustCompile(`/ggml-org/llama\.cpp/releases/tag/(b\d+)`)
	reAssetHref  = regexp.MustCompile(`href="(/ggml-org/llama\.cpp/releases/download/[^"]+\.zip)"`)
	reWinCUDAZip = regexp.MustCompile(`^llama-b\d+-bin-win-cuda-(\d+)\.(\d+)-x64\.zip$`)
)

// GPUInfo summarizes detected local GPU capabilities for choosing an engine variant.
type GPUInfo struct {
	OS                 string `json:"os"`
	Arch               string `json:"arch"`
	HasNVIDIA          bool   `json:"has_nvidia"`
	GPUName            string `json:"gpu_name,omitempty"`
	DriverVersion      string `json:"driver_version,omitempty"`
	RecommendedVariant string `json:"recommended_variant"`
}

// InstallProgress reports live status of downloading and extracting llama.cpp.
type InstallProgress struct {
	State           string `json:"state"` // idle, checking, downloading, extracting, done, error
	Variant         string `json:"variant,omitempty"`
	Tag             string `json:"tag,omitempty"`
	CurrentFile     string `json:"current_file,omitempty"`
	FileIndex       int    `json:"file_index"`
	TotalFiles      int    `json:"total_files"`
	DownloadedBytes int64  `json:"downloaded_bytes"`
	TotalBytes      int64  `json:"total_bytes"`
	Percent         int    `json:"percent"`
	TargetDir       string `json:"target_dir"`
	Message         string `json:"message,omitempty"`
	Error           string `json:"error,omitempty"`
}

// AssetDownload describes one official release archive to download.
type AssetDownload struct {
	Name string
	URL  string
}

// DefaultRuntimeDir returns <exeDir>/runtime/llama.cpp (fallback to cwd).
func DefaultRuntimeDir() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "runtime", "llama.cpp")
	}
	if wd, err := os.Getwd(); err == nil {
		return filepath.Join(wd, "runtime", "llama.cpp")
	}
	return filepath.Join("runtime", "llama.cpp")
}

// DetectGPU checks whether an NVIDIA GPU is present via nvidia-smi.
func DetectGPU() GPUInfo {
	info := GPUInfo{
		OS:                 runtime.GOOS,
		Arch:               runtime.GOARCH,
		RecommendedVariant: "vulkan",
	}
	if runtime.GOOS != "windows" {
		info.RecommendedVariant = "cpu"
		return info
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu=name,driver_version", "--format=csv,noheader")
	configureCmd(cmd)
	out, err := cmd.Output()
	if err == nil {
		line := strings.TrimSpace(strings.Split(strings.TrimSpace(string(out)), "\n")[0])
		if line != "" {
			parts := strings.Split(line, ",")
			info.HasNVIDIA = true
			info.GPUName = strings.TrimSpace(parts[0])
			if len(parts) > 1 {
				info.DriverVersion = strings.TrimSpace(parts[1])
			}
			// Vulkan is still recommended by default for fast ~40MB download & compatibility;
			// UI also highlights CUDA for NVIDIA RTX users.
			info.RecommendedVariant = "vulkan"
		}
	}
	return info
}

// Installer downloads and extracts official llama.cpp binaries on user request.
type Installer struct {
	mu           sync.Mutex
	targetDir    string
	progress     InstallProgress
	cancel       context.CancelFunc
	client       *http.Client
	releasesURL  string
	expandedBase string
	downloadBase string
}

// NewInstaller creates an Installer targeting targetDir.
func NewInstaller(targetDir string) *Installer {
	if targetDir == "" {
		targetDir = DefaultRuntimeDir()
	}
	return &Installer{
		targetDir: targetDir,
		progress: InstallProgress{
			State:     "idle",
			TargetDir: targetDir,
		},
		client: &http.Client{
			Transport: &http.Transport{
				Proxy: http.ProxyFromEnvironment,
			},
		},
		releasesURL:  LlamaReleasesPage,
		expandedBase: LlamaExpandedAssets,
		downloadBase: GitHubDownloadBase,
	}
}

// TargetDir returns the destination directory for llama-server.
func (ins *Installer) TargetDir() string {
	ins.mu.Lock()
	defer ins.mu.Unlock()
	return ins.targetDir
}

// Status returns a snapshot of the installer progress.
func (ins *Installer) Status() InstallProgress {
	ins.mu.Lock()
	defer ins.mu.Unlock()
	return ins.progress
}

// Cancel aborts an in-flight download if one is running.
func (ins *Installer) Cancel() {
	ins.mu.Lock()
	cancel := ins.cancel
	ins.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Start begins downloading and extracting the chosen variant asynchronously.
// onComplete is invoked with the located llama-server path when extraction succeeds.
func (ins *Installer) Start(variant, mirrorPrefix string, onComplete func(enginePath string)) error {
	variant = strings.ToLower(strings.TrimSpace(variant))
	if variant == "" {
		variant = "vulkan"
	}
	if variant != "vulkan" && variant != "cuda" && variant != "cpu" {
		return fmt.Errorf("不支持的引擎版本：%s（仅支持 vulkan / cuda / cpu）", variant)
	}
	if runtime.GOOS != "windows" {
		return errors.New("当前内置一键下载仅支持 Windows x64，其他系统请通过官方链接手动下载并放入 runtime/llama.cpp")
	}

	mirrorPrefix = strings.TrimSpace(mirrorPrefix)
	if mirrorPrefix != "" && !strings.HasPrefix(mirrorPrefix, "http://") && !strings.HasPrefix(mirrorPrefix, "https://") {
		return errors.New("加速前缀必须以 http:// 或 https:// 开头")
	}
	if mirrorPrefix != "" && !strings.HasSuffix(mirrorPrefix, "/") {
		mirrorPrefix += "/"
	}

	ins.mu.Lock()
	if ins.progress.State == "checking" || ins.progress.State == "downloading" || ins.progress.State == "extracting" {
		ins.mu.Unlock()
		return errors.New("正在下载引擎中，请稍候或先取消当前任务")
	}
	ctx, cancel := context.WithCancel(context.Background())
	ins.cancel = cancel
	ins.progress = InstallProgress{
		State:     "checking",
		Variant:   variant,
		TargetDir: ins.targetDir,
		Message:   "正在获取 ggml-org/llama.cpp 最新发布版本...",
	}
	ins.mu.Unlock()

	go ins.run(ctx, variant, mirrorPrefix, onComplete)
	return nil
}

func (ins *Installer) run(ctx context.Context, variant, mirrorPrefix string, onComplete func(string)) {
	defer func() {
		ins.mu.Lock()
		ins.cancel = nil
		ins.mu.Unlock()
	}()

	tag, assets, err := ins.resolveAssets(ctx, variant, mirrorPrefix)
	if err != nil {
		ins.fail(err)
		return
	}

	ins.update(func(p *InstallProgress) {
		p.State = "downloading"
		p.Tag = tag
		p.TotalFiles = len(assets)
		p.Message = fmt.Sprintf("找到最新版本 %s，开始下载 %d 个官方压缩包...", tag, len(assets))
	})

	tmpFiles := make([]string, 0, len(assets))
	defer func() {
		for _, f := range tmpFiles {
			_ = os.Remove(f)
		}
	}()

	for idx, asset := range assets {
		ins.update(func(p *InstallProgress) {
			p.FileIndex = idx + 1
			p.CurrentFile = asset.Name
			p.DownloadedBytes = 0
			p.TotalBytes = 0
			p.Percent = 0
			p.Message = fmt.Sprintf("正在下载 (%d/%d)：%s", idx+1, len(assets), asset.Name)
		})

		tmpPath, dlErr := ins.downloadToTemp(ctx, asset.URL, asset.Name)
		if dlErr != nil {
			ins.fail(dlErr)
			return
		}
		tmpFiles = append(tmpFiles, tmpPath)
	}

	ins.update(func(p *InstallProgress) {
		p.State = "extracting"
		p.Percent = 100
		p.Message = "下载完成，正在校验并解压到 runtime\\llama.cpp ..."
	})

	if err := os.MkdirAll(ins.targetDir, 0755); err != nil {
		ins.fail(fmt.Errorf("创建目标目录失败：%w", err))
		return
	}

	for idx, zf := range tmpFiles {
		ins.update(func(p *InstallProgress) {
			p.CurrentFile = assets[idx].Name
			p.Message = fmt.Sprintf("正在解压 (%d/%d)：%s", idx+1, len(tmpFiles), assets[idx].Name)
		})
		if err := extractZipSafe(zf, ins.targetDir); err != nil {
			ins.fail(fmt.Errorf("解压 %s 失败：%w", assets[idx].Name, err))
			return
		}
	}

	engineExe := filepath.Join(ins.targetDir, "llama-server.exe")
	if _, err := os.Stat(engineExe); err != nil {
		ins.fail(errors.New("解压完成但未找到 llama-server.exe，请尝试手动下载"))
		return
	}

	if onComplete != nil {
		onComplete(engineExe)
	}

	ins.update(func(p *InstallProgress) {
		p.State = "done"
		p.Percent = 100
		p.Error = ""
		p.Message = fmt.Sprintf("已成功安装 llama.cpp %s（%s 版），现在可以直接点击“▶ 启动模型”！", tag, strings.ToUpper(variant))
	})
}

func (ins *Installer) resolveAssets(ctx context.Context, variant, mirrorPrefix string) (string, []AssetDownload, error) {
	relHTML, err := ins.fetchText(ctx, ins.releasesURL)
	if err != nil {
		return "", nil, fmt.Errorf("无法访问 GitHub Releases（请检查网络/代理，或使用下方手动下载方式）：%w", err)
	}
	matches := reBuildTag.FindAllStringSubmatch(relHTML, -1)
	if len(matches) == 0 {
		return "", nil, errors.New("未在 llama.cpp 发布页解析到最新版本号，请使用下方手动下载方式")
	}
	tag := matches[0][1]

	assetsHTML, err := ins.fetchText(ctx, ins.expandedBase+tag)
	if err != nil {
		return "", nil, fmt.Errorf("获取版本 %s 文件列表失败：%w", tag, err)
	}

	hrefMatches := reAssetHref.FindAllStringSubmatch(assetsHTML, -1)
	byName := make(map[string]string, len(hrefMatches))
	for _, m := range hrefMatches {
		relPath := m[1]
		name := filepath.Base(relPath)
		byName[name] = ins.downloadBase + relPath
	}

	selected, err := selectWindowsAssets(tag, variant, byName)
	if err != nil {
		return "", nil, err
	}
	if mirrorPrefix != "" {
		for i := range selected {
			selected[i].URL = mirrorPrefix + selected[i].URL
		}
	}
	return tag, selected, nil
}

// selectWindowsAssets chooses the right zip files for Windows x64 from a release asset map.
func selectWindowsAssets(tag, variant string, byName map[string]string) ([]AssetDownload, error) {
	switch variant {
	case "vulkan":
		name := fmt.Sprintf("llama-%s-bin-win-vulkan-x64.zip", tag)
		if u, ok := byName[name]; ok {
			return []AssetDownload{{Name: name, URL: u}}, nil
		}
		for n, u := range byName {
			if strings.HasSuffix(n, "-bin-win-vulkan-x64.zip") && strings.HasPrefix(n, "llama-") {
				return []AssetDownload{{Name: n, URL: u}}, nil
			}
		}
		return nil, fmt.Errorf("版本 %s 中未找到 Windows Vulkan 安装包", tag)

	case "cpu":
		name := fmt.Sprintf("llama-%s-bin-win-cpu-x64.zip", tag)
		if u, ok := byName[name]; ok {
			return []AssetDownload{{Name: name, URL: u}}, nil
		}
		for n, u := range byName {
			if strings.HasSuffix(n, "-bin-win-cpu-x64.zip") && strings.HasPrefix(n, "llama-") {
				return []AssetDownload{{Name: n, URL: u}}, nil
			}
		}
		return nil, fmt.Errorf("版本 %s 中未找到 Windows CPU 安装包", tag)

	case "cuda":
		type cudaCand struct {
			major  int
			minor  int
			verStr string
			main   AssetDownload
			rt     *AssetDownload
		}
		var cands []cudaCand
		for name, u := range byName {
			m := reWinCUDAZip.FindStringSubmatch(name)
			if m == nil {
				continue
			}
			maj, _ := strconv.Atoi(m[1])
			min, _ := strconv.Atoi(m[2])
			verStr := m[1] + "." + m[2]
			c := cudaCand{
				major:  maj,
				minor:  min,
				verStr: verStr,
				main:   AssetDownload{Name: name, URL: u},
			}
			rtName := fmt.Sprintf("cudart-llama-bin-win-cuda-%s-x64.zip", verStr)
			if rtURL, ok := byName[rtName]; ok {
				c.rt = &AssetDownload{Name: rtName, URL: rtURL}
			}
			cands = append(cands, c)
		}
		if len(cands) == 0 {
			return nil, fmt.Errorf("版本 %s 中未找到 Windows CUDA 安装包", tag)
		}
		sort.Slice(cands, func(i, j int) bool {
			// Prefer candidates that also have matching cudart zip, then highest CUDA version.
			if (cands[i].rt != nil) != (cands[j].rt != nil) {
				return cands[i].rt != nil
			}
			if cands[i].major != cands[j].major {
				return cands[i].major > cands[j].major
			}
			return cands[i].minor > cands[j].minor
		})
		best := cands[0]
		out := []AssetDownload{best.main}
		if best.rt != nil {
			out = append(out, *best.rt)
		}
		return out, nil
	}
	return nil, fmt.Errorf("未知版本：%s", variant)
}

func (ins *Installer) fetchText(ctx context.Context, rawURL string) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "lan-llm-bridge/1.0")
	resp, err := ins.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (ins *Installer) downloadToTemp(ctx context.Context, rawURL, name string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "lan-llm-bridge/1.0")
	resp, err := ins.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("下载 %s 失败：%w", name, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("下载 %s 返回 HTTP %d", name, resp.StatusCode)
	}

	tmp, err := os.CreateTemp("", "llama-dl-*.zip.part")
	if err != nil {
		return "", fmt.Errorf("创建临时文件失败：%w", err)
	}
	tmpPath := tmp.Name()

	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 64*1024)
	lastReport := time.Now()

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := tmp.Write(buf[:n]); wErr != nil {
				_ = tmp.Close()
				_ = os.Remove(tmpPath)
				return "", fmt.Errorf("写入临时文件失败：%w", wErr)
			}
			downloaded += int64(n)
			if time.Since(lastReport) >= 200*time.Millisecond {
				lastReport = time.Now()
				pct := 0
				if total > 0 {
					pct = int(downloaded * 100 / total)
					if pct > 100 {
						pct = 100
					}
				}
				ins.update(func(p *InstallProgress) {
					p.DownloadedBytes = downloaded
					p.TotalBytes = total
					p.Percent = pct
				})
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			if errors.Is(ctx.Err(), context.Canceled) {
				return "", errors.New("已取消下载")
			}
			return "", fmt.Errorf("读取下载流中断：%w", readErr)
		}
	}

	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	ins.update(func(p *InstallProgress) {
		p.DownloadedBytes = downloaded
		p.TotalBytes = total
		p.Percent = 100
	})
	return tmpPath, nil
}

// extractZipSafe extracts a zip archive into destDir while blocking Zip Slip traversal.
func extractZipSafe(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("压缩包无效或已损坏：%w", err)
	}
	defer zr.Close()

	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	destPrefix := absDest + string(filepath.Separator)

	for _, f := range zr.File {
		// Prevent Zip Slip (../ traversal)
		target := filepath.Join(absDest, filepath.FromSlash(f.Name))
		absTarget, err := filepath.Abs(target)
		if err != nil {
			return err
		}
		if absTarget != absDest && !strings.HasPrefix(absTarget, destPrefix) {
			return fmt.Errorf("检测到不安全的压缩包路径：%s", f.Name)
		}

		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(absTarget, 0755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(absTarget), 0755); err != nil {
			return err
		}

		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(absTarget, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode()|0644)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		closeOutErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeOutErr != nil {
			return closeOutErr
		}
	}
	return nil
}

func (ins *Installer) update(fn func(p *InstallProgress)) {
	ins.mu.Lock()
	defer ins.mu.Unlock()
	fn(&ins.progress)
}

func (ins *Installer) fail(err error) {
	ins.mu.Lock()
	defer ins.mu.Unlock()
	ins.progress.State = "error"
	ins.progress.Error = err.Error()
	ins.progress.Message = "下载或解压失败，可重试或点击下方“打开目录”手动放入引擎"
}
