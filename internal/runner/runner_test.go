package runner

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestFindEngineUsesConfiguredPathAndDirectory(t *testing.T) {
	dir := t.TempDir()
	name := "llama-server"
	if runtime.GOOS == "windows" {
		name = "llama-server.exe"
	}
	fakeExe := filepath.Join(dir, name)
	if err := os.WriteFile(fakeExe, []byte("fake"), 0755); err != nil {
		t.Fatal(err)
	}

	got, ok := FindEngine(fakeExe)
	if !ok || got != fakeExe {
		t.Fatalf("FindEngine(file) = (%q, %v), want (%q, true)", got, ok, fakeExe)
	}

	got, ok = FindEngine(dir)
	if !ok || got != fakeExe {
		t.Fatalf("FindEngine(dir) = (%q, %v), want (%q, true)", got, ok, fakeExe)
	}
}

func TestRunnerDefaultStatus(t *testing.T) {
	r := New("")
	st := r.Status()
	if st.State != StateStopped {
		t.Fatalf("default state = %q, want %q", st.State, StateStopped)
	}
	if st.EngineFound {
		t.Fatalf("expected EngineFound=false when enginePath is empty")
	}
	if st.Logs == nil {
		t.Fatalf("expected non-nil Logs slice")
	}
}

func TestBuildArgsDefault(t *testing.T) {
	args, err := BuildArgs(Options{
		ModelPath: `D:\models\qwen.gguf`,
		Alias:     "qwen",
		CtxSize:   8192,
		GPULayers: 99,
		Port:      18080,
	})
	if err != nil {
		t.Fatalf("BuildArgs failed: %v", err)
	}
	want := []string{
		"-m", `D:\models\qwen.gguf`,
		"--host", "127.0.0.1",
		"--port", "18080",
		"-c", "8192",
		"--alias", "qwen",
		"-ngl", "99",
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("BuildArgs = %v, want %v", args, want)
	}
}

func TestBuildArgsMoEAndMTPAndKVAndPLEAndExtra(t *testing.T) {
	args, err := BuildArgs(Options{
		ModelPath:       `D:\models\qwen4.gguf`,
		Alias:           "qwen4-35b",
		CtxSize:         16384,
		GPULayers:       99,
		Port:            18080,
		MoECacheFit:     true,
		EnableMTP:       true,
		KVQuant:         "q8_0",
		DisableThinking: true,
		SingleSlot:      true,
		PLEPath:         `"D:\models\qwen4-ple.gguf"`,
		ExtraArgs:       `--lora "D:\models\repair lora.gguf" --load-mode dio`,
	})
	if err != nil {
		t.Fatalf("BuildArgs failed: %v", err)
	}
	want := []string{
		"-m", `D:\models\qwen4.gguf`,
		"--host", "127.0.0.1",
		"--port", "18080",
		"-c", "16384",
		"--alias", "qwen4-35b",
		"--moe-cache-fit",
		"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0",
		"--spec-type", "draft-mtp",
		"--reasoning-budget", "0",
		"-np", "1",
		"--ple", filepath.Clean(`D:\models\qwen4-ple.gguf`),
		"--lora", `D:\models\repair lora.gguf`,
		"--load-mode", "dio",
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("BuildArgs = %#v\nwant      = %#v", args, want)
	}
}

func TestBuildArgsValidationErrors(t *testing.T) {
	if _, err := BuildArgs(Options{ModelPath: "a.gguf", KVQuant: "q2_k"}); err == nil {
		t.Fatalf("expected error for unsupported KVQuant")
	}
	if _, err := BuildArgs(Options{ModelPath: "a.gguf", ExtraArgs: `--lora "unclosed.gguf`}); err == nil {
		t.Fatalf("expected error for unclosed quote in ExtraArgs")
	}
}
