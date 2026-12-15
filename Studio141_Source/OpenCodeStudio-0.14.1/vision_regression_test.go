package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLegacyModelImageModeMigration(t *testing.T) {
	for _, proto := range []string{protocolChat, protocolResponses} {
		t.Run(proto, func(t *testing.T) {
			var calls atomic.Int32
			raw := fixtureImage(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var b map[string]any
				if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
					t.Error(e)
					w.WriteHeader(400)
					return
				}
				content, _ := json.Marshal(b)
				if !bytes.Contains(content, []byte("data:image/png;base64,"+raw)) || !bytes.Contains(content, []byte(`"detail":"auto"`)) {
					t.Error("legacy config did not transmit image")
				}
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if proto == protocolResponses {
					w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"seen"}]}]}`))
				} else {
					w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"seen"}}]}`))
				}
			}))
			defer srv.Close()
			root := t.TempDir()
			// Exact old format, including omitted vision flag. No model settings edits are necessary.
			b, _ := json.Marshal(map[string]any{"old": map[string]any{"id": "old", "name": "old", "baseURL": srv.URL + "/v1", "model": "custom-model", "protocol": proto, "context": 65536}})
			if e := os.WriteFile(filepath.Join(root, "models.json"), b, 0600); e != nil {
				t.Fatal(e)
			}
			c, e := NewCore(root)
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			var configs []Model
			json.Unmarshal(request(t, c, "GET", "/api/config/models", nil, 200), &configs)
			if len(configs) != 1 || configs[0].VisionMode != "auto" {
				t.Fatal("legacy missing vision should be auto", configs)
			}
			s := workflowSession(t, c)
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: "old", ProviderID: "go"}}, 200)
			prompt := PromptRequest{Text: "inspect", Attachments: []AttachmentRequest{{Name: "screenshot.png", Image: raw}}}
			request(t, c, "POST", base+"/prompt", prompt, 200)
			waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
			c.mu.Lock()
			state := c.sessions[s.ID].LastState
			c.mu.Unlock()
			if calls.Load() != 1 || state != "succeeded" {
				t.Fatal("legacy model image request failed", state)
			}
			request(t, c, "POST", "/api/config/models", map[string]any{"id": "old", "baseURL": srv.URL, "model": "custom-model", "protocol": proto, "visionMode": "text_only"}, 200)
			request(t, c, "POST", base+"/prompt", prompt, 400)
			if calls.Load() != 1 {
				t.Fatal("text-only should not call provider")
			}
		})
	}
}

func TestVisionProbeChecksActualPixels(t *testing.T) {
	for _, proto := range []string{protocolChat, protocolResponses} {
		t.Run(proto, func(t *testing.T) {
			var blind atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var b map[string]any
				if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
					t.Error(e)
					w.WriteHeader(400)
					return
				}
				field := "messages"
				if proto == protocolResponses {
					field = "input"
				}
				if b["tools"] != nil || b["instructions"] != nil {
					t.Error("probe sent tools or instructions")
				}
				msgs, ok := b[field].([]any)
				if !ok || len(msgs) != 1 {
					t.Error("probe sent history")
					w.WriteHeader(400)
					return
				}
				m := msgs[0].(map[string]any)
				parts := m["content"].([]any)
				if len(parts) != 2 {
					t.Error("probe content incorrect")
					w.WriteHeader(400)
					return
				}
				im := parts[1].(map[string]any)
				var u string
				if proto == protocolResponses {
					u = im["image_url"].(string)
				} else {
					u = im["image_url"].(map[string]any)["url"].(string)
				}
				d, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(u, "data:image/png;base64,"))
				if e != nil {
					t.Error(e)
					w.WriteHeader(400)
					return
				}
				pic, e := png.Decode(bytes.NewReader(d))
				if e != nil {
					t.Error(e)
					w.WriteHeader(400)
					return
				}
				palette := map[[3]uint32]string{{65535, 0, 0}: "RED", {0, 46260, 0}: "GREEN", {0, 0, 65535}: "BLUE", {65535, 65535, 0}: "YELLOW", {0, 0, 0}: "BLACK", {65535, 65535, 65535}: "WHITE"}
				colors := []string{}
				for _, p := range [][2]int{{64, 64}, {192, 64}, {64, 192}, {192, 192}} {
					r, g, b, _ := pic.At(p[0], p[1]).RGBA()
					name := palette[[3]uint32{r, g, b}]
					if name == "" {
						t.Error("bad pixel")
					}
					colors = append(colors, name)
				}
				reply := strings.Join(colors, " ")
				if blind.Load() {
					reply = "OK"
				}
				w.Header().Set("Content-Type", "application/json")
				if proto == protocolResponses {
					json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": reply}}}}})
				} else {
					json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": reply}}}})
				}
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			payload := map[string]any{"baseURL": srv.URL, "model": "custom", "protocol": proto, "testVision": true}
			var result map[string]any
			json.Unmarshal(request(t, c, "POST", "/api/config/models/test", payload, 200), &result)
			if result["visionTest"] != true {
				t.Fatal("missing vision test result")
			}
			blind.Store(true)
			request(t, c, "POST", "/api/config/models/test", payload, 400)
			payload["visionMode"] = "text_only"
			request(t, c, "POST", "/api/config/models/test", payload, 400)
		})
	}
}
