package models

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	maxScanDepth = 4
	gb           = 1024 * 1024 * 1024
)

var validOllamaModelName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)

// ScannedModel represents a local model file or Ollama manifest found on disk.
type ScannedModel struct {
	Name            string `json:"name"`
	Path            string `json:"path"`
	Directory       string `json:"directory"`
	SizeBytes       int64  `json:"size_bytes"`
	SizeHuman       string `json:"size_human"`
	Format          string `json:"format"`
	FitHint         string `json:"fit_hint"`
	OllamaModelfile string `json:"ollama_modelfile,omitempty"`
	OllamaImportCmd string `json:"ollama_import_cmd,omitempty"`
	LlamaServerCmd  string `json:"llama_server_cmd,omitempty"`
}

// PathWarning reports an issue encountered while scanning a configured path.
type PathWarning struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ScanResult summarizes all models found across configured local paths.
type ScanResult struct {
	Paths    []string       `json:"paths"`
	Models   []ScannedModel `json:"models"`
	Warnings []PathWarning  `json:"warnings"`
}

// OnlineStatus holds backend connectivity and live model names.
type OnlineStatus struct {
	Online bool     `json:"online"`
	Models []string `json:"models"`
	Error  string   `json:"error,omitempty"`
}

// ImportResult holds the outcome of attempting to import a GGUF file into Ollama.
type ImportResult struct {
	Success   bool   `json:"success"`
	Message   string `json:"message"`
	ModelName string `json:"model_name"`
	Modelfile string `json:"modelfile"`
	CLICmd    string `json:"cli_cmd"`
}

// ScanPaths scans user-supplied folders and .gguf files for local models.
func ScanPaths(paths []string) ScanResult {
	res := ScanResult{
		Paths:    append([]string(nil), paths...),
		Models:   []ScannedModel{},
		Warnings: []PathWarning{},
	}
	seen := make(map[string]struct{})

	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		p = strings.Trim(p, `"`)
		info, err := os.Stat(p)
		if err != nil {
			msg := "路径不存在或无法访问"
			if errors.Is(err, os.ErrNotExist) {
				msg = "路径不存在，请检查盘符和文件夹名"
			} else if errors.Is(err, os.ErrPermission) {
				msg = "没有权限读取该路径"
			}
			res.Warnings = append(res.Warnings, PathWarning{Path: p, Message: msg})
			continue
		}

		if !info.IsDir() {
			if strings.EqualFold(filepath.Ext(p), ".gguf") {
				addUnique(&res.Models, seen, buildGGUFModel(p, info.Size()))
			} else {
				res.Warnings = append(res.Warnings, PathWarning{
					Path:    p,
					Message: "不是 .gguf 模型文件或文件夹",
				})
			}
			continue
		}

		// Detect Ollama model directory layout (manifests/registry.ollama.ai/library/...).
		ollamaModels := scanOllamaLayout(p)
		for _, m := range ollamaModels {
			addUnique(&res.Models, seen, m)
		}

		// Recursively scan for .gguf files up to maxScanDepth.
		baseDepth := pathDepth(p)
		_ = filepath.WalkDir(p, func(cur string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if d.IsDir() {
				if pathDepth(cur)-baseDepth >= maxScanDepth {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.EqualFold(filepath.Ext(cur), ".gguf") {
				return nil
			}
			fi, fiErr := d.Info()
			if fiErr != nil {
				return nil
			}
			addUnique(&res.Models, seen, buildGGUFModel(cur, fi.Size()))
			return nil
		})
	}

	sort.Slice(res.Models, func(i, j int) bool {
		if res.Models[i].Format != res.Models[j].Format {
			return res.Models[i].Format < res.Models[j].Format
		}
		return strings.ToLower(res.Models[i].Name) < strings.ToLower(res.Models[j].Name)
	})
	return res
}

func addUnique(list *[]ScannedModel, seen map[string]struct{}, m ScannedModel) {
	key := strings.ToLower(filepath.Clean(m.Path)) + "|" + m.Format + "|" + m.Name
	if _, ok := seen[key]; ok {
		return
	}
	seen[key] = struct{}{}
	*list = append(*list, m)
}

func pathDepth(p string) int {
	clean := filepath.Clean(p)
	return len(strings.Split(clean, string(filepath.Separator)))
}

func buildGGUFModel(fullPath string, size int64) ScannedModel {
	clean := filepath.Clean(fullPath)
	base := filepath.Base(clean)
	alias := SuggestAlias(base)
	modelfile := fmt.Sprintf("FROM \"%s\"", clean)
	return ScannedModel{
		Name:            base,
		Path:            clean,
		Directory:       filepath.Dir(clean),
		SizeBytes:       size,
		SizeHuman:       HumanBytes(size),
		Format:          "GGUF",
		FitHint:         ComputeFitHint(size),
		OllamaModelfile: modelfile,
		OllamaImportCmd: fmt.Sprintf("ollama create %s -f Modelfile", alias),
		LlamaServerCmd:  fmt.Sprintf("llama-server -m \"%s\" --port 8080", clean),
	}
}

func scanOllamaLayout(root string) []ScannedModel {
	manifestDir := filepath.Join(root, "manifests", "registry.ollama.ai", "library")
	entries, err := os.ReadDir(manifestDir)
	if err != nil {
		return nil
	}
	blobsDir := filepath.Join(root, "blobs")

	var found []ScannedModel
	for _, modelEntry := range entries {
		if !modelEntry.IsDir() {
			continue
		}
		modelDir := filepath.Join(manifestDir, modelEntry.Name())
		tagEntries, err := os.ReadDir(modelDir)
		if err != nil {
			continue
		}
		for _, tagEntry := range tagEntries {
			if tagEntry.IsDir() {
				continue
			}
			manifestPath := filepath.Join(modelDir, tagEntry.Name())
			totalSize := sumOllamaManifestSize(manifestPath, blobsDir)
			name := modelEntry.Name() + ":" + tagEntry.Name()
			found = append(found, ScannedModel{
				Name:      name,
				Path:      manifestPath,
				Directory: root,
				SizeBytes: totalSize,
				SizeHuman: HumanBytes(totalSize),
				Format:    "Ollama",
				FitHint:   ComputeFitHint(totalSize),
			})
		}
	}
	return found
}

func sumOllamaManifestSize(manifestPath, blobsDir string) int64 {
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return 0
	}
	var manifest struct {
		Layers []struct {
			Digest string `json:"digest"`
			Size   int64  `json:"size"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return 0
	}
	var total int64
	for _, layer := range manifest.Layers {
		if layer.Size > 0 {
			total += layer.Size
			continue
		}
		if layer.Digest != "" {
			blobName := strings.ReplaceAll(layer.Digest, ":", "-")
			if fi, err := os.Stat(filepath.Join(blobsDir, blobName)); err == nil {
				total += fi.Size()
			}
		}
	}
	return total
}

// SuggestAlias creates a safe default Ollama model alias from a GGUF filename.
func SuggestAlias(filename string) string {
	name := strings.TrimSuffix(filename, filepath.Ext(filename))
	name = strings.ToLower(name)
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			b.WriteRune(r)
		} else if r == '_' || r == ' ' {
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		return "local-model"
	}
	if len(out) > 48 {
		out = strings.Trim(out[:48], "-.")
	}
	return out
}

// ComputeFitHint returns a beginner-friendly memory/VRAM hint based on model size.
func ComputeFitHint(size int64) string {
	if size <= 0 {
		return "未获取到文件大小"
	}
	switch {
	case size <= 6*gb:
		return "适合 8GB 显存流畅运行"
	case size <= 10*gb:
		return "8GB 显存较吃紧 / 推荐 12GB+ 显存"
	default:
		return "需要大显存或大内存卸载，8GB 显存会较慢"
	}
}

// HumanBytes formats byte counts cleanly.
func HumanBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	const unit = 1024
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 3; v /= unit {
		div *= unit
		exp++
	}
	units := []string{"KB", "MB", "GB", "TB"}
	return fmt.Sprintf("%.2f %s", float64(n)/float64(div), units[exp])
}

// FetchOnlineModels queries the configured OpenAI-compatible backend (or Ollama /api/tags fallback).
func FetchOnlineModels(ctx context.Context, backendURL, backendAPIKey string) OnlineStatus {
	base := strings.TrimRight(strings.TrimSpace(backendURL), "/")
	if base == "" {
		return OnlineStatus{Online: false, Models: []string{}, Error: "未配置本地模型服务地址"}
	}

	client := &http.Client{Timeout: 3 * time.Second}
	models, err := fetchOpenAIModels(ctx, client, base+"/v1/models", backendAPIKey)
	if err == nil {
		return OnlineStatus{Online: true, Models: models}
	}
	firstErr := err

	// Fallback for Ollama native endpoint.
	tags, tagErr := fetchOllamaTags(ctx, client, base+"/api/tags")
	if tagErr == nil {
		return OnlineStatus{Online: true, Models: tags}
	}

	return OnlineStatus{
		Online: false,
		Models: []string{},
		Error:  friendlyBackendError(firstErr),
	}
}

func fetchOpenAIModels(ctx context.Context, client *http.Client, endpoint, apiKey string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		if item.ID != "" {
			out = append(out, item.ID)
		}
	}
	sort.Strings(out)
	return out, nil
}

func fetchOllamaTags(ctx context.Context, client *http.Client, endpoint string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(payload.Models))
	for _, item := range payload.Models {
		if item.Name != "" {
			out = append(out, item.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}

func friendlyBackendError(err error) string {
	s := err.Error()
	if strings.Contains(s, "refused") || strings.Contains(s, "actively refused") {
		return "本地模型服务未启动（连接被拒绝）"
	}
	if strings.Contains(s, "timeout") || strings.Contains(s, "deadline exceeded") {
		return "连接本地模型服务超时"
	}
	return "无法连接本地模型服务：" + s
}

// ImportGGUFToOllama sends a /api/create request to Ollama for a local .gguf file.
func ImportGGUFToOllama(ctx context.Context, backendURL, modelName, ggufPath string) ImportResult {
	cleanPath := filepath.Clean(strings.Trim(strings.TrimSpace(ggufPath), `"`))
	modelName = strings.TrimSpace(modelName)
	modelfile := fmt.Sprintf("FROM \"%s\"", cleanPath)
	cliCmd := fmt.Sprintf("ollama create %s -f Modelfile", modelName)

	if !validOllamaModelName.MatchString(modelName) {
		return ImportResult{
			Success:   false,
			Message:   "模型名称只允许字母、数字和 . _ : / -",
			ModelName: modelName,
			Modelfile: modelfile,
			CLICmd:    cliCmd,
		}
	}
	if !strings.EqualFold(filepath.Ext(cleanPath), ".gguf") {
		return ImportResult{
			Success:   false,
			Message:   "仅支持导入 .gguf 文件",
			ModelName: modelName,
			Modelfile: modelfile,
			CLICmd:    cliCmd,
		}
	}
	info, err := os.Stat(cleanPath)
	if err != nil || info.IsDir() {
		return ImportResult{
			Success:   false,
			Message:   "找不到该 .gguf 文件，请检查路径",
			ModelName: modelName,
			Modelfile: modelfile,
			CLICmd:    cliCmd,
		}
	}

	base := strings.TrimRight(strings.TrimSpace(backendURL), "/")
	client := &http.Client{Timeout: 120 * time.Second}

	// Try legacy Modelfile format first, then newer `from` format if Ollama rejects it.
	payloads := []map[string]any{
		{"name": modelName, "modelfile": modelfile, "stream": false},
		{"model": modelName, "from": cleanPath, "stream": false},
	}

	var lastErr string
	for _, bodyMap := range payloads {
		data, _ := json.Marshal(bodyMap)
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/create", bytes.NewReader(data))
		if reqErr != nil {
			lastErr = reqErr.Error()
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		resp, doErr := client.Do(req)
		if doErr != nil {
			lastErr = friendlyBackendError(doErr)
			break
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return ImportResult{
				Success:   true,
				Message:   fmt.Sprintf("已成功导入模型 %s 到 Ollama", modelName),
				ModelName: modelName,
				Modelfile: modelfile,
				CLICmd:    cliCmd,
			}
		}
		lastErr = fmt.Sprintf("Ollama 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	return ImportResult{
		Success:   false,
		Message:   "自动导入失败（" + lastErr + "）。你可以复制下方 Modelfile 内容手动执行 ollama create。",
		ModelName: modelName,
		Modelfile: modelfile,
		CLICmd:    cliCmd,
	}
}
