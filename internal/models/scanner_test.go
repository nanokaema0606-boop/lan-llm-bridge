package models

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanPathsFindsNestedGGUFAndOllama(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "qwen", "4bit")
	if err := os.MkdirAll(nested, 0755); err != nil {
		t.Fatal(err)
	}
	ggufPath := filepath.Join(nested, "qwen3-8b-q4_k_m.gguf")
	if err := os.WriteFile(ggufPath, []byte("fake-gguf-content"), 0644); err != nil {
		t.Fatal(err)
	}

	// Simulate an Ollama layout with manifest + blob.
	manifestDir := filepath.Join(root, "manifests", "registry.ollama.ai", "library", "qwen3")
	blobsDir := filepath.Join(root, "blobs")
	if err := os.MkdirAll(manifestDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(blobsDir, 0755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"layers":[{"digest":"sha256:abc123","size":5368709120}]}`
	if err := os.WriteFile(filepath.Join(manifestDir, "8b"), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}

	res := ScanPaths([]string{root, filepath.Join(root, "missing-dir")})
	if len(res.Warnings) != 1 {
		t.Fatalf("expected 1 warning for missing dir, got %d: %+v", len(res.Warnings), res.Warnings)
	}
	if len(res.Models) != 2 {
		t.Fatalf("expected 2 models (1 GGUF + 1 Ollama), got %d: %+v", len(res.Models), res.Models)
	}

	var sawGGUF, sawOllama bool
	for _, m := range res.Models {
		if m.Format == "GGUF" && m.Name == "qwen3-8b-q4_k_m.gguf" {
			sawGGUF = true
			if m.LlamaServerCmd == "" || m.OllamaModelfile == "" {
				t.Fatalf("expected helper commands for GGUF model: %+v", m)
			}
		}
		if m.Format == "Ollama" && m.Name == "qwen3:8b" {
			sawOllama = true
			if m.SizeBytes != 5368709120 {
				t.Fatalf("expected Ollama size 5368709120, got %d", m.SizeBytes)
			}
		}
	}
	if !sawGGUF || !sawOllama {
		t.Fatalf("missing expected model types: sawGGUF=%v sawOllama=%v models=%+v", sawGGUF, sawOllama, res.Models)
	}
}
