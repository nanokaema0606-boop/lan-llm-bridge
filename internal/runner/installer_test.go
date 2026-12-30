package runner

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestSelectWindowsAssets(t *testing.T) {
	assets := map[string]string{
		"llama-b13810-bin-win-vulkan-x64.zip":  "https://github.com/ggml-org/llama.cpp/releases/download/b13810/llama-b13810-bin-win-vulkan-x64.zip",
		"llama-b13810-bin-win-cpu-x64.zip":     "https://github.com/ggml-org/llama.cpp/releases/download/b13810/llama-b13810-bin-win-cpu-x64.zip",
		"llama-b13810-bin-win-cuda-12.4-x64.zip": "https://github.com/ggml-org/llama.cpp/releases/download/b13810/llama-b13810-bin-win-cuda-12.4-x64.zip",
		"cudart-llama-bin-win-cuda-12.4-x64.zip": "https://github.com/ggml-org/llama.cpp/releases/download/b13810/cudart-llama-bin-win-cuda-12.4-x64.zip",
		"llama-b13810-bin-win-cuda-13.5-x64.zip": "https://github.com/ggml-org/llama.cpp/releases/download/b13810/llama-b13810-bin-win-cuda-13.5-x64.zip",
		"cudart-llama-bin-win-cuda-13.5-x64.zip": "https://github.com/ggml-org/llama.cpp/releases/download/b13810/cudart-llama-bin-win-cuda-13.5-x64.zip",
	}

	vk, err := selectWindowsAssets("b13810", "vulkan", assets)
	if err != nil || len(vk) != 1 || vk[0].Name != "llama-b13810-bin-win-vulkan-x64.zip" {
		t.Fatalf("vulkan selection failed: %+v err=%v", vk, err)
	}

	cu, err := selectWindowsAssets("b13810", "cuda", assets)
	if err != nil || len(cu) != 2 || cu[0].Name != "llama-b13810-bin-win-cuda-13.5-x64.zip" || cu[1].Name != "cudart-llama-bin-win-cuda-13.5-x64.zip" {
		t.Fatalf("cuda selection should pick highest pair 13.5: %+v err=%v", cu, err)
	}

	cpu, err := selectWindowsAssets("b13810", "cpu", assets)
	if err != nil || len(cpu) != 1 || cpu[0].Name != "llama-b13810-bin-win-cpu-x64.zip" {
		t.Fatalf("cpu selection failed: %+v err=%v", cpu, err)
	}
}

func TestExtractZipSafeBlocksZipSlip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("../escape.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("evil"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	zpath := filepath.Join(t.TempDir(), "bad.zip")
	if err := os.WriteFile(zpath, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	if err := extractZipSafe(zpath, filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatalf("expected Zip Slip error, got nil")
	}
}

func TestInstallerEndToEndWithMockServer(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-specific download flow")
	}

	// Build a valid fake vulkan zip containing llama-server.exe
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	f, err := zw.Create("llama-server.exe")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("fake-llama-server"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases":
			_, _ = w.Write([]byte(`<a href="/ggml-org/llama.cpp/releases/tag/b13810">b13810</a>`))
		case "/expanded/b13810":
			_, _ = w.Write([]byte(`<a href="/ggml-org/llama.cpp/releases/download/b13810/llama-b13810-bin-win-vulkan-x64.zip">dl</a>`))
		case "/ggml-org/llama.cpp/releases/download/b13810/llama-b13810-bin-win-vulkan-x64.zip":
			_, _ = w.Write(zipBuf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "runtime", "llama.cpp")
	ins := NewInstaller(dst)
	ins.releasesURL = srv.URL + "/releases"
	ins.expandedBase = srv.URL + "/expanded/"
	ins.downloadBase = srv.URL

	doneCh := make(chan string, 1)
	if err := ins.Start("vulkan", "", func(p string) { doneCh <- p }); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	select {
	case got := <-doneCh:
		if got != filepath.Join(dst, "llama-server.exe") {
			t.Fatalf("unexpected engine path: %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("installer timed out, status=%+v", ins.Status())
	}

	// Wait briefly for final state update
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ins.Status().State == "done" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := ins.Status(); st.State != "done" {
		t.Fatalf("expected state=done, got %+v", st)
	}
}
