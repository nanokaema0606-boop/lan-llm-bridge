package proxy

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nanokaema0606-boop/lan-llm-bridge/internal/config"
)

func newTestGateway(t *testing.T, backendURL string) (*Gateway, *config.Store, *PairTokenManager) {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store, _, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Update(func(c *config.Config) error {
		c.BackendURL = backendURL
		c.LANEnabled = true
		c.AllowTailscale = false
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tokens := &PairTokenManager{}
	gw, err := NewGateway(store, tokens)
	if err != nil {
		t.Fatal(err)
	}
	return gw, store, tokens
}

func TestGatewayAuthLANStreamingAndSetup(t *testing.T) {
	mockBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if got := r.Header.Get("Authorization"); got != "" {
				t.Errorf("expected gateway API key to be stripped upstream, got %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen3:8b"}]}`)
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			for i := 1; i <= 3; i++ {
				_, _ = fmt.Fprintf(w, "data: {\"chunk\":%d}\n\n", i)
				if fl != nil {
					fl.Flush()
				}
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockBackend.Close()

	gw, store, tokens := newTestGateway(t, mockBackend.URL)
	h := gw.Handler()
	apiKey := store.Get().APIKey

	// 1. Public IP rejected (403)
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.RemoteAddr = "8.8.8.8:12345"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("public IP /health got %d, want 403", rr.Code)
	}

	// 2. LAN IP /health allowed (200)
	req = httptest.NewRequest(http.MethodGet, "/health", nil)
	req.RemoteAddr = "192.168.1.50:12345"
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("LAN /health got %d, want 200", rr.Code)
	}

	// 3. CORS preflight (204)
	req = httptest.NewRequest(http.MethodOptions, "/v1/models", nil)
	req.RemoteAddr = "192.168.1.50:12345"
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS got %d, want 204", rr.Code)
	}
	if rr.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("missing CORS header")
	}

	// 4. Missing/wrong API key rejected (401)
	for _, hdr := range []string{"", "wrong-key"} {
		req = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.RemoteAddr = "192.168.1.50:12345"
		if hdr != "" {
			req.Header.Set("Authorization", "Bearer "+hdr)
		}
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("bad key %q got %d, want 401", hdr, rr.Code)
		}
	}

	// 5. Valid Bearer key accepted (200)
	req = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = "192.168.1.50:12345"
	req.Header.Set("Authorization", "Bearer "+apiKey)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "qwen3:8b") {
		t.Fatalf("valid Bearer got %d body=%s", rr.Code, rr.Body.String())
	}

	// 6. Valid x-api-key accepted (200)
	req = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = "192.168.1.50:12345"
	req.Header.Set("x-api-key", apiKey)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("valid x-api-key got %d, want 200", rr.Code)
	}

	// 7. SSE streaming forwarded intact
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	req.RemoteAddr = "192.168.1.50:12345"
	req.Header.Set("Authorization", "Bearer "+apiKey)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	body := rr.Body.String()
	if rr.Code != http.StatusOK || !strings.Contains(body, `"chunk":1`) || !strings.Contains(body, `"chunk":3`) || !strings.Contains(body, "[DONE]") {
		t.Fatalf("SSE forward unexpected: code=%d body=%q", rr.Code, body)
	}

	// 8. /setup rejects invalid token (403)
	req = httptest.NewRequest(http.MethodGet, "/setup?t=badtoken", nil)
	req.RemoteAddr = "192.168.1.50:12345"
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("bad /setup token got %d, want 403", rr.Code)
	}

	// 9. /setup with valid token serves API URL, Key, and online model (200)
	tok, _, err := tokens.GetOrCreate(true)
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/setup?t="+tok, nil)
	req.Host = "192.168.1.10:8787"
	req.RemoteAddr = "192.168.1.50:12345"
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("valid /setup got %d, want 200", rr.Code)
	}
	setupBody := rr.Body.String()
	for _, want := range []string{"http://192.168.1.10:8787/v1", apiKey, "qwen3:8b"} {
		if !strings.Contains(setupBody, want) {
			t.Fatalf("/setup body missing %q", want)
		}
	}
}

func TestGatewayModelOverrideAndUnwrap(t *testing.T) {
	var seenModel string
	var seenMaxTokens int
	mockBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model     string `json:"model"`
			MaxTokens int    `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenModel = body.Model
		seenMaxTokens = body.MaxTokens
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer mockBackend.Close()

	gw, store, _ := newTestGateway(t, mockBackend.URL)
	h := gw.Handler()
	apiKey := store.Get().APIKey

	// Verify statusRecorder.Unwrap() exposes underlying ResponseWriter for WebSocket hijacking.
	base := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: base, status: http.StatusOK}
	if rec.Unwrap() != base {
		t.Fatalf("statusRecorder.Unwrap() did not return underlying ResponseWriter")
	}

	// Default empty ModelOverride passes original model untouched.
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-haiku-4-5","max_tokens":128}`))
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || seenModel != "claude-haiku-4-5" || seenMaxTokens != 128 {
		t.Fatalf("passthrough got code=%d model=%q max_tokens=%d", rr.Code, seenModel, seenMaxTokens)
	}

	// Enable ModelOverride and confirm /v1/messages model is rewritten while other fields stay intact.
	_, err := store.Update(func(c *config.Config) error {
		c.ModelOverride = "qwen3-8b"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-haiku-4-5","max_tokens":256}`))
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || seenModel != "qwen3-8b" || seenMaxTokens != 256 {
		t.Fatalf("override got code=%d model=%q max_tokens=%d", rr.Code, seenModel, seenMaxTokens)
	}
}
