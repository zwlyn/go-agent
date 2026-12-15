package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Test the persistence path independently of Windows. Production uses DPAPI.
func testCodec(t *testing.T) keyCodec {
	t.Helper()
	b, e := aes.NewCipher(make([]byte, 32))
	if e != nil {
		t.Fatal(e)
	}
	g, e := cipher.NewGCM(b)
	if e != nil {
		t.Fatal(e)
	}
	return keyCodec{
		seal: func(key, scope string) (string, error) {
			n := make([]byte, g.NonceSize())
			if _, e := io.ReadFull(rand.Reader, n); e != nil {
				return "", e
			}
			return base64.StdEncoding.EncodeToString(g.Seal(n, n, []byte(key), []byte(scope))), nil
		},
		open: func(s, scope string) (string, error) {
			b, e := base64.StdEncoding.DecodeString(s)
			if e != nil {
				return "", e
			}
			if len(b) < g.NonceSize() {
				return "", fmt.Errorf("short ciphertext")
			}
			p, e := g.Open(nil, b[:g.NonceSize()], b[g.NonceSize():], []byte(scope))
			return string(p), e
		},
	}
}
func TestRememberKeyAndRestartRealRequest(t *testing.T) {
	t.Setenv("STUDIO_MISSING_TEST_ENV", "")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer key-from-launcher-test" || r.URL.Path != "/v1/responses" {
			t.Errorf("bad request path or auth")
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}]}`)
	}))
	defer srv.Close()
	root := t.TempDir()
	codec := testCodec(t)
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	c.codec = codec
	cfg := map[string]any{"baseURL": srv.URL, "model": "test", "protocol": "responses", "keyEnv": "STUDIO_MISSING_TEST_ENV", "apiKey": "  Bearer key-from-launcher-test  ", "rememberKey": true}
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", cfg, 200), &m)
	cfg["id"] = m.ID
	cfg["apiKey"] = ""
	cfg["keyEnv"] = ""
	request(t, c, "POST", "/api/config/models", cfg, 200)
	c.Close()
	disk, e := os.ReadFile(filepath.Join(root, "models.json"))
	if e != nil || !strings.Contains(string(disk), "sealedKey") || strings.Contains(string(disk), "key-from-launcher-test") {
		t.Fatal("bad encrypted config")
	}
	restored, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	restored.codec = codec
	defer restored.Close()
	view := string(request(t, restored, "GET", "/api/config/models", nil, 200))
	if strings.Contains(view, "sealedKey") || strings.Contains(view, "key-from-launcher-test") || !strings.Contains(view, `"hasKey":true`) {
		t.Fatal(view)
	}
	request(t, restored, "POST", "/api/config/models/test", cfg, 200)
	var sess Session
	json.Unmarshal(request(t, restored, "POST", "/api/session", map[string]any{}, 200), &sess)
	request(t, restored, "POST", "/api/session/"+sess.ID+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
	request(t, restored, "POST", "/api/session/"+sess.ID+"/prompt", map[string]any{"text": "hello"}, 200)
	waitFor(t, func() bool { restored.mu.Lock(); defer restored.mu.Unlock(); return len(restored.active) == 0 })
	if calls.Load() != 2 {
		t.Fatalf("calls %d", calls.Load())
	}
	restored.mu.Lock()
	history := restored.sessions[sess.ID].History
	restored.mu.Unlock()
	if len(history) < 2 || history[len(history)-1].Content != "OK" {
		t.Fatal(history)
	}
	cfg["forgetKey"] = true
	request(t, restored, "POST", "/api/config/models", cfg, 200)
	disk, _ = os.ReadFile(filepath.Join(root, "models.json"))
	if strings.Contains(string(disk), "sealedKey") {
		t.Fatal("credential not removed")
	}
}
func TestRememberKeyEndpointIsolation(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.codec = testCodec(t)
	cfg := map[string]any{"baseURL": "https://example.test/v1", "model": "test", "apiKey": "example-secret", "rememberKey": true}
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", cfg, 200), &m)
	changed := m
	changed.BaseURL = "https://other.test/v1"
	key, _, e := c.modelKey(changed, "", false)
	if e != nil || key != "" {
		t.Fatal("key inherited at another address")
	}
	cfg["id"] = m.ID
	cfg["baseURL"] = changed.BaseURL
	cfg["apiKey"] = ""
	request(t, c, "POST", "/api/config/models", cfg, 200)
	if c.sealedKeys[m.ID] != "" || c.keys[m.ID] != "" {
		t.Fatal("old credential retained")
	}
}
