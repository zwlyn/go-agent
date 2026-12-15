package main

import (
	"context"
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
	"time"
)

func TestOverflowClassification(t *testing.T) {
	for _, x := range []struct {
		status int
		body   string
		want   bool
	}{
		{400, `{"error":{"code":"context_length_exceeded","message":"too long"}}`, true},
		{400, `{"error":{"type":"exceed_context_size_error","message":"request too big"}}`, true},
		{400, `{"error":{"type":"invalid_request_error","message":"prompt is too long: 100000 tokens > 64000 maximum"}}`, true},
		{422, `{"error":{"message":"input length exceeds limit"}}`, true},
		{500, `{"error":{"code":"context_length_exceeded","message":"overflow"}}`, true},
		{413, `<html>Request Entity Too Large</html>`, false},
		{401, `{"error":{"message":"maximum context length"}}`, false},
		{429, `{"error":{"message":"maximum context length"}}`, false},
		{400, `{"error":{"message":"invalid API parameter max_tokens"}}`, false},
	} {
		t.Run(fmt.Sprint(x.status, x.body), func(t *testing.T) {
			r := httptest.NewRecorder()
			r.WriteHeader(x.status)
			fmt.Fprint(r, x.body)
			res := r.Result()
			res.Request = httptest.NewRequest("POST", "http://localhost/v1/chat/completions", nil)
			e := providerError(res, "")
			if isContextOverflow(e) != x.want {
				t.Fatal(e, x.want)
			}
			if x.want {
				if _, ok := retryDelay(e, 0, time.Now()); ok {
					t.Fatal("ordinary retry on overflow")
				}
			}
		})
	}
}
func TestOverflowWireProtocols(t *testing.T) {
	for _, x := range []struct {
		protocol string
		stream   bool
		reply    string
		want     bool
	}{
		{protocolChat, false, `{"error":{"code":"context_length_exceeded","message":"overflow"}}`, true},
		{protocolChat, true, "data: {\"error\":{\"code\":\"context_length_exceeded\",\"message\":\"overflow\"}}\n\n", true},
		{protocolResponses, false, `{"status":"failed","error":{"code":"context_length_exceeded","message":"overflow"}}`, true},
		{protocolResponses, true, "data: {\"type\":\"error\",\"code\":\"context_length_exceeded\",\"message\":\"overflow\"}\n\n", true},
		{protocolMessages, false, `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long"}}`, true},
		{protocolMessages, true, "data: {\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"message\":\"prompt is too long\"}}\n\n", true},
		{protocolChat, false, `{"choices":[{"message":{"role":"assistant","content":"partial"},"finish_reason":"length"}]}`, false},
		{protocolResponses, true, "data: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"}}}\n\n", false},
	} {
		t.Run(fmt.Sprintf("%s/%v/%v", x.protocol, x.stream, x.want), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if x.stream {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				fmt.Fprint(w, x.reply)
			}))
			defer srv.Close()
			_, _, e := completeWithTools(context.Background(), Model{BaseURL: srv.URL + "/v1", Model: "test", Protocol: x.protocol, Stream: x.stream, Context: 65536}, "", []ChatMessage{{Role: "user", Content: "task"}}, nil, func(string) {})
			if e == nil || isContextOverflow(e) != x.want {
				t.Fatal(e, x.want)
			}
		})
	}
}
func TestOverflowRecoveryEndToEnd(t *testing.T) {
	var calls, summaries atomic.Int32
	var firstBytes atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Messages []ChatMessage
			Tools    []any
		}
		if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
			t.Error(e)
			w.WriteHeader(400)
			return
		}
		if len(q.Tools) == 0 {
			summaries.Add(1)
			answer(w, "保留编码001和容差0.5，继续处理当前任务。")
			return
		}
		b, _ := json.Marshal(q.Messages)
		switch calls.Add(1) {
		case 1:
			firstBytes.Store(int64(len(b)))
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"code":"context_length_exceeded","message":"overflow"}}`)
		case 2:
			if int64(len(b)) >= firstBytes.Load() || !strings.Contains(string(b), "容差0.5") || !strings.Contains(string(b), "当前请求必须保留") {
				t.Error("did not preserve task in smaller request", len(b))
			}
			answer(w, "done")
		default:
			t.Error("unexpected replay")
			answer(w, "done")
		}
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	old := []ChatMessage{{Role: "user", Content: "编码001，容差0.5。" + strings.Repeat("历史说明", 1300)}, {Role: "assistant", Content: "历史回复"}}
	c.mu.Lock()
	c.sessions[s.ID].History = old
	c.mu.Unlock()
	request(t, c, "POST", "/api/session/"+s.ID+"/prompt", map[string]string{"text": "当前请求必须保留"}, 200)
	runFinished(t, c, s.ID)
	v := c.sessions[s.ID]
	if v.LastState != "succeeded" || calls.Load() != 2 || summaries.Load() == 0 || v.Checkpoint == nil || v.Budget.Recovered != 1 || v.History[0].Content != old[0].Content {
		t.Fatalf("state=%s calls=%d summary=%d budget=%+v msgs=%+v", v.LastState, calls.Load(), summaries.Load(), v.Budget, v.Messages)
	}
	if c.models[v.Model.ID].Context != 65536 {
		t.Fatal("permanent model changed")
	}
	restored, e := NewCore(c.root)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	if restored.sessions[s.ID].Checkpoint == nil || restored.sessions[s.ID].History[0].Content != old[0].Content {
		t.Fatal("history/checkpoint lost")
	}
}
func TestOverflowWithinToolTurnNoReplay(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Messages []ChatMessage
			Tools    []any
		}
		json.NewDecoder(r.Body).Decode(&q)
		switch calls.Add(1) {
		case 1:
			answer(w, "", testCall("r1", "read_file", `{"path":"large.txt","limit":2000}`))
		case 2:
			if len(q.Messages) < 4 || len(q.Messages[len(q.Messages)-1].Content) < 10000 {
				t.Error("expected large output")
			}
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"code":"context_length_exceeded","message":"overflow"}}`)
		case 3:
			if len(q.Messages) != 4 || q.Messages[1].Content != "inspect" || q.Messages[2].ToolCalls[0].ID != "r1" || q.Messages[3].ToolCallID != "r1" || !strings.Contains(q.Messages[3].Content, "shortened") {
				t.Errorf("invalid recovery projection: roles=%d", len(q.Messages))
			}
			answer(w, "done")
		default:
			t.Error("unexpected request")
			answer(w, "done")
		}
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	if e = os.WriteFile(filepath.Join(s.Location.Directory, "large.txt"), []byte(strings.Repeat("0123456789abcdefghij\n", 1400)), 0600); e != nil {
		t.Fatal(e)
	}
	request(t, c, "POST", "/api/session/"+s.ID+"/prompt", map[string]string{"text": "inspect"}, 200)
	runFinished(t, c, s.ID)
	v := c.sessions[s.ID]
	if calls.Load() != 3 || v.LastState != "succeeded" || v.Budget.Recovered != 1 || len(v.History) != 4 || len(v.History[2].Content) < 10000 {
		t.Fatalf("state=%s calls=%d budget=%+v messages=%+v", v.LastState, calls.Load(), v.Budget, v.Messages)
	}
}
func TestOverflowStopsWhenDisabledOrStillRejected(t *testing.T) {
	for _, disabled := range []bool{true, false} {
		t.Run(fmt.Sprint(disabled), func(t *testing.T) {
			var calls, summaries atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct{ Tools []any }
				json.NewDecoder(r.Body).Decode(&q)
				if len(q.Tools) == 0 {
					summaries.Add(1)
					answer(w, "summary")
					return
				}
				calls.Add(1)
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":{"code":"context_length_exceeded","message":"overflow"}}`)
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			c.mu.Lock()
			c.sessions[s.ID].History = []ChatMessage{{Role: "user", Content: strings.Repeat("old history ", 3000)}, {Role: "assistant", Content: "old"}}
			if disabled {
				f := false
				c.preferences.CompactionAuto = &f
			}
			c.mu.Unlock()
			request(t, c, "POST", "/api/session/"+s.ID+"/prompt", map[string]string{"text": "new"}, 200)
			runFinished(t, c, s.ID)
			want := int32(2)
			if disabled {
				want = 1
			}
			if calls.Load() != want || c.sessions[s.ID].LastState != "failed" || disabled && summaries.Load() != 0 || len(c.sessions[s.ID].History) != 3 {
				t.Fatal(calls.Load(), summaries.Load(), c.sessions[s.ID].LastState)
			}
		})
	}
}

func TestOverflowSummaryRetryAndFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			var main, summary atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					Tools    []any
					Messages []ChatMessage
				}
				json.NewDecoder(r.Body).Decode(&q)
				if len(q.Tools) == 0 {
					n := summary.Add(1)
					if fail || n == 1 {
						w.WriteHeader(400)
						fmt.Fprint(w, `{"error":{"code":"context_length_exceeded","message":"overflow"}}`)
						return
					}
					answer(w, "summary retains important constraints")
					return
				}
				if main.Add(1) == 1 {
					w.WriteHeader(400)
					fmt.Fprint(w, `{"error":{"code":"context_length_exceeded","message":"overflow"}}`)
					return
				}
				answer(w, "done")
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			c.mu.Lock()
			c.sessions[s.ID].History = []ChatMessage{{Role: "user", Content: strings.Repeat("old history ", 1200)}, {Role: "assistant", Content: "old"}}
			c.mu.Unlock()
			request(t, c, "POST", "/api/session/"+s.ID+"/prompt", map[string]string{"text": "new"}, 200)
			runFinished(t, c, s.ID)
			v := c.sessions[s.ID]
			if fail {
				if v.LastState != "failed" || main.Load() != 1 || summary.Load() != 2 || v.Checkpoint != nil || len(v.History) != 3 {
					t.Fatal(v.LastState, main.Load(), summary.Load(), v.Checkpoint)
				}
			} else {
				if v.LastState != "succeeded" || main.Load() != 2 || summary.Load() < 2 || v.Checkpoint == nil {
					t.Fatal(v.LastState, main.Load(), summary.Load(), v.Messages)
				}
			}
		})
	}
}
func TestOverflowCancellationAndAttachment(t *testing.T) {
	var entered = make(chan struct{})
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		count.Add(1)
		close(entered)
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, e := summarizePrefix(ctx, Model{BaseURL: srv.URL + "/v1", Model: "test", Context: 32768}, "", []ChatMessage{{Role: "user", Content: "older"}}, "")
		result <- e
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("summary not started")
	}
	cancel()
	select {
	case e := <-result:
		if e == nil || count.Load() != 1 {
			t.Fatal(e, count.Load())
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not stop summary")
	}
	// The latest message's image is part of the mandatory tail even when a large
	// earlier turn is compacted. The original bytes remain identical.
	im, _, imageErr := visionProbeImage()
	if imageErr != nil {
		t.Fatal(imageErr)
	}
	pdf, pdfErr := pdfFromBytes("test.pdf", []byte("%PDF-1.4\n% test\n%%EOF\n"))
	if pdfErr != nil {
		t.Fatal(pdfErr)
	}
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	raw := []ChatMessage{{Role: "user", Content: strings.Repeat("old ", 6000)}, {Role: "assistant", Content: "old"}, {Role: "user", Content: "latest", Images: []ImageSnapshot{im}, PDFs: []PDFSnapshot{pdf}}}
	sum := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q map[string]any
		json.NewDecoder(r.Body).Decode(&q)
		b, _ := json.Marshal(q)
		if strings.Contains(string(b), im.Data) || strings.Contains(string(b), pdf.Data) {
			t.Error("image bytes in summary")
		}
		answer(w, "summary")
	}))
	defer sum.Close()
	m := Model{ID: "model", BaseURL: sum.URL + "/v1", Model: "test", Context: 65536, PDF: true}
	c.sessions[s.ID].History = raw
	tools := toolsForSession(modeAsk, false)
	rejected := append([]ChatMessage{{Role: "system", Content: "system"}}, raw...)
	view, _, _, e := c.recoverOverflow(context.Background(), s.ID, m, "", "system", raw, rejected, tools, ContextBudget{Limit: 65536, Reserve: 8192})
	if e != nil || len(view) != 2 || len(view[1].Images) != 1 || view[1].Images[0].Data != im.Data || raw[2].Images[0].Data != im.Data || len(view[1].PDFs) != 1 || view[1].PDFs[0].Data != pdf.Data || raw[2].PDFs[0].Data != pdf.Data {
		t.Fatal(e, len(view))
	}
}

func TestOverflowNativeProtocolRecovery(t *testing.T) {
	for _, protocol := range []string{protocolResponses, protocolMessages} {
		t.Run(protocol, func(t *testing.T) {
			var n, summaries atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q map[string]any
				json.NewDecoder(r.Body).Decode(&q)
				b, _ := json.Marshal(q)
				if q["tools"] == nil {
					summaries.Add(1)
				} else if n.Add(1) == 1 {
					w.WriteHeader(400)
					fmt.Fprint(w, `{"error":{"code":"context_length_exceeded","message":"too long"}}`)
					return
				} else if !strings.Contains(string(b), "new task") || !strings.Contains(string(b), "retained context") || strings.Contains(string(b), strings.Repeat("old ", 100)) {
					t.Error("incorrect compacted request")
				}
				if protocol == protocolResponses {
					fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"retained context"}]}]}`)
				} else {
					fmt.Fprint(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":"retained context"}]}`)
				}
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			var m Model
			json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"name": "test", "baseURL": srv.URL, "model": "test", "protocol": protocol, "context": 65536}, 200), &m)
			s := workflowSession(t, c)
			request(t, c, "POST", "/api/session/"+s.ID+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
			c.mu.Lock()
			c.sessions[s.ID].History = []ChatMessage{{Role: "user", Content: strings.Repeat("old ", 5000)}, {Role: "assistant", Content: "old"}}
			c.mu.Unlock()
			request(t, c, "POST", "/api/session/"+s.ID+"/prompt", map[string]string{"text": "new task"}, 200)
			runFinished(t, c, s.ID)
			if n.Load() != 2 || summaries.Load() == 0 || c.sessions[s.ID].LastState != "succeeded" {
				t.Fatal(n.Load(), summaries.Load(), c.sessions[s.ID].LastState, c.sessions[s.ID].Messages)
			}
		})
	}
}
