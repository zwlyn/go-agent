package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func fixtureImage(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 16))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var b bytes.Buffer
	if e := png.Encode(&b, img); e != nil {
		t.Fatal(e)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}
func TestImageValidationAndBudget(t *testing.T) {
	raw := fixtureImage(t)
	im, n, e := validateImage("截图.png", raw)
	if e != nil || im.MIME != "image/png" || im.Width != 32 || im.Height != 16 || n == 0 {
		t.Fatalf("invalid image: %v %v", im, e)
	}
	for _, bad := range []string{"not base64", base64.StdEncoding.EncodeToString([]byte("<svg onload=alert(1)>")), base64.StdEncoding.EncodeToString(make([]byte, 2<<20+1))} {
		if _, _, e := validateImage("x.png", bad); e == nil {
			t.Fatal("accepted invalid data")
		}
	}
	if _, _, e = validateImage("../x.png", raw); e == nil {
		t.Fatal("unsafe name")
	}
	msg := ChatMessage{Role: "user", Content: "inspect", Images: []ImageSnapshot{im}}
	if estimateMessage(msg) > 1000 {
		t.Fatal("base64 counted as text")
	}
	if _, e = chatWire([]ChatMessage{msg}, false); e == nil {
		t.Fatal("nonvision accepted image")
	}
	p, e := preparePromptContent(t.TempDir(), PromptRequest{Attachments: []AttachmentRequest{{Name: "a.png", Image: raw}, {Name: "b.png", Image: raw}}})
	if e != nil || len(p.Images) != 1 || len(p.Attachments) != 0 || p.ModelText == "" {
		t.Fatalf("image dedup failed: %v", e)
	}
}
func TestImageProviderBothProtocolsAndRetry(t *testing.T) {
	for _, protocol := range []string{protocolChat, protocolResponses} {
		t.Run(protocol, func(t *testing.T) {
			raw := fixtureImage(t)
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var b map[string]any
				if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
					t.Error(e)
					w.WriteHeader(400)
					return
				}
				key, kind := "messages", "image_url"
				if protocol == protocolResponses {
					key, kind = "input", "input_image"
				}
				data, _ := json.Marshal(b[key])
				if !strings.Contains(string(data), "data:image/png;base64,"+raw) || !strings.Contains(string(data), `"type":"`+kind+`"`) || strings.Contains(string(data), `"images":`) {
					t.Error("wrong provider image payload")
				}
				if calls.Add(1) == 2 && strings.Contains(string(data), "first-answer-only") {
					t.Error("old assistant answer replayed")
				}
				w.Header().Set("Content-Type", "application/json")
				if protocol == protocolResponses {
					w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"first-answer-only"}]}]}`))
				} else {
					w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"first-answer-only"}}]}`))
				}
			}))
			defer srv.Close()
			root := t.TempDir()
			c, e := NewCore(root)
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := workflowSession(t, c)
			base := "/api/session/" + s.ID
			var m Model
			json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"baseURL": srv.URL, "model": "vision", "protocol": protocol, "context": 8192, "vision": true}, 200), &m)
			request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
			request(t, c, "POST", base+"/prompt", PromptRequest{Text: "inspect", Attachments: []AttachmentRequest{{Name: "截图.png", Image: raw}}}, 200)
			waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
			c.mu.Lock()
			stored := c.sessions[s.ID]
			if stored.LastState != "succeeded" || len(stored.Messages) != 2 || len(stored.Messages[0].Images) != 1 {
				c.mu.Unlock()
				t.Fatal("image history not saved")
			}
			mid := stored.Messages[1].ID
			originalCount := len(stored.History)
			c.mu.Unlock()
			var branch struct {
				ID string `json:"id"`
			}
			json.Unmarshal(request(t, c, "POST", base+"/message/"+mid+"/retry", map[string]any{"text": "inspect again"}, 200), &branch)
			if branch.ID == s.ID || branch.ID == "" {
				t.Fatal("not independent branch")
			}
			waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[branch.ID] == nil })
			c.mu.Lock()
			defer c.mu.Unlock()
			b := c.sessions[branch.ID]
			if len(c.sessions[s.ID].History) != originalCount || b.Messages[0].Text != "inspect again" || len(b.Messages[0].Images) != 1 || b.LastState != "succeeded" || calls.Load() != 2 {
				t.Fatal("bad retry state")
			}
			if _, e := os.Stat(filepath.Join(root, "sessions", b.ID+".json")); e != nil {
				t.Fatal(e)
			}
		})
	}
}
func TestRetryBoundaryAndNoSideEffectReplay(t *testing.T) {
	s := &Session{Messages: []DisplayMessage{{ID: "u1", Type: "user", Text: "old"}, {ID: "a1", Type: "assistant"}, {ID: "u2", Type: "user", Text: "new"}, {ID: "a2", Type: "assistant"}, {ID: "a3", Type: "assistant"}}, History: []ChatMessage{{Role: "user", Content: "old"}, {Role: "assistant", Content: "old reply"}, {Role: "user", Content: "new"}, {Role: "assistant", ToolCalls: []ToolCall{{ID: "call", Function: FunctionCall{Name: "write_file"}}}}, {Role: "tool", ToolCallID: "call", Content: "already done"}, {Role: "assistant", Content: "new reply"}}}
	mi, hi, p, e := retryContent(s, "a3")
	if e != nil || mi != 2 || hi != 2 || p.Text != "new" {
		t.Fatalf("wrong retry boundary: %d %d %v", mi, hi, e)
	}
	if _, _, _, e = retryContent(s, "missing"); e == nil {
		t.Fatal("unknown message accepted")
	}
}

func TestImageHistoryBudgetAndPersistence(t *testing.T) {
	im, _, e := validateImage("x.png", fixtureImage(t))
	if e != nil {
		t.Fatal(e)
	}
	// Simulate encoded-size accounting separately from image validation.
	big := im
	big.Data = strings.Repeat("A", 4<<20)
	h := []ChatMessage{{Role: "user", Content: "old", Images: []ImageSnapshot{big}}, {Role: "assistant", Content: "done"}, {Role: "user", Content: "new", Images: []ImageSnapshot{big}}}
	view, b, e := prepareHistory(h, "sys", 65536)
	if e != nil || b.Dropped != 2 || len(view) != 2 || view[1].Content != "new" {
		t.Fatalf("wire budget not enforced: %v %v", b, e)
	}
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	s := workflowSession(t, c)
	c.mu.Lock()
	v := c.sessions[s.ID]
	v.Messages = []DisplayMessage{{ID: "u", Type: "user", Images: []ImageSnapshot{im}}}
	v.History = []ChatMessage{{Role: "user", Content: "inspect", Images: []ImageSnapshot{im}}}
	v.Queue = []QueuedPrompt{{ID: "q", Content: &PromptContent{Text: "queued", ModelText: "queued", Images: []ImageSnapshot{im}}}}
	e = c.save(v)
	c.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	c.Close()
	c2, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer c2.Close()
	v = c2.sessions[s.ID]
	if v.Messages[0].Images[0].Data != im.Data || v.History[0].Images[0].Hash != im.Hash || v.Queue[0].Content.Images[0].Data != im.Data {
		t.Fatal("image snapshots lost on restart")
	}
}
