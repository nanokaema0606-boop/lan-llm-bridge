package runner

import (
	"os"
	"path/filepath"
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
