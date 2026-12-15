package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"opencode-studio/internal/runcontrol"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadLoopGuard(t *testing.T) {
	var g runcontrol.ReadLoopGuard
	a := testCall("one", "read_file", `{"path":"x","offset":1}`)
	b := testCall("two", "read_file", `{ "offset": 1, "path":"x" }`)
	ob, ok := observation(a, "same", "finished", false)
	if !ok {
		t.Fatal("not eligible")
	}
	ob2, _ := observation(b, "same", "finished", false)
	if ob != ob2 {
		t.Fatal("args not normalized")
	}
	for i := 1; i <= 5; i++ {
		if g.Record([]runcontrol.Observation{ob}, true) != i {
			t.Fatal(i)
		}
	}
	for i := 0; i < 10; i++ {
		g.Record(nil, false)
	}
	if g.Record([]runcontrol.Observation{ob}, true) != 1 {
		t.Fatal("window did not expire")
	}
	for _, tool := range []string{"job_status", "write_stdin", "browser", "shell", "write_file", "mcp_call"} {
		if _, ok := observation(testCall("id", tool, `{}`), "same", "finished", false); ok {
			t.Fatal(tool)
		}
	}
	if _, ok := observation(a, "same", "finished", true); ok {
		t.Fatal("media eligible")
	}
}
func TestRunReadLoopStopAndChange(t *testing.T) {
	for _, change := range []bool{false, true} {
		t.Run(fmt.Sprint(change), func(t *testing.T) {
			var n atomic.Int32
			var warned atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body strings.Builder
				_, _ = io.Copy(&body, r.Body)
				if strings.Contains(body.String(), "Runtime detected repeated identical") {
					warned.Store(true)
				}
				k := n.Add(1)
				if change && k == 4 {
					answer(w, "done")
					return
				}
				answer(w, "", testCall(fmt.Sprint(k), "list_files", `{"path":"."}`))
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			request(t, c, "POST", "/api/session/"+s.ID+"/prompt", map[string]string{"text": "test"}, 200)
			runFinished(t, c, s.ID)
			got := c.sessions[s.ID]
			if !warned.Load() {
				t.Fatal("missing warning")
			}
			if change {
				if n.Load() != 4 || got.LastState != "succeeded" {
					t.Fatal(n.Load(), got.LastState)
				}
			} else if n.Load() != 5 || got.LastState != "failed" || !strings.Contains(got.Messages[len(got.Messages)-1].Error, "无进展") {
				t.Fatal(n.Load(), got.LastState)
			}
		})
	}
}
func TestModelWaitProtocols(t *testing.T) {
	for _, protocol := range []string{protocolChat, protocolResponses, protocolMessages} {
		for _, progress := range []bool{false, true} {
			t.Run(protocol+fmt.Sprint(progress), func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					f := w.(http.Flusher)
					if progress {
						switch protocol {
						case protocolChat:
							fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
						case protocolResponses:
							fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n")
						case protocolMessages:
							fmt.Fprint(w, "data: {\"type\":\"message_start\",\"message\":{}}\n\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"partial\"}}\n\n")
						}
					}
					f.Flush()
					tick := time.NewTicker(10 * time.Millisecond)
					defer tick.Stop()
					for {
						select {
						case <-r.Context().Done():
							return
						case <-tick.C:
							fmt.Fprint(w, ": heartbeat\n\n")
							f.Flush()
						}
					}
				}))
				defer srv.Close()
				m := Model{BaseURL: srv.URL, Model: "test", Stream: true, Protocol: protocol}
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_, _, err := completeWithWait(ctx, m, "", []ChatMessage{{Role: "user", Content: "test"}}, nil, func(string) {}, 250*time.Millisecond, 120*time.Millisecond)
				var timeout *runcontrol.ModelWaitError
				if !errors.As(err, &timeout) || timeout.First == progress {
					t.Fatalf("expected watchdog first=%v: %v", !progress, err)
				}
			})
		}
	}
}
func TestModelWaitProgressAndCancel(t *testing.T) {
	ctx, g := runcontrol.StartModelWait(context.Background(), time.Second, 200*time.Millisecond)
	defer g.Close()
	for i := 0; i < 4; i++ {
		runcontrol.MarkModelProgress(ctx)
		time.Sleep(45 * time.Millisecond)
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
	}
	parent, cancel := context.WithCancel(context.Background())
	other, og := runcontrol.StartModelWait(parent, time.Second, time.Second)
	defer og.Close()
	cancel()
	<-other.Done()
	if !errors.Is(context.Cause(other), context.Canceled) {
		t.Fatal(context.Cause(other))
	}
}
func TestSSEToolWithoutFinishRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"x","function":{"name":"write_file","arguments":"{\"path\":\"bad\",\"content\":\"bad\"}"}}]}}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	_, _, e := completeWithTools(context.Background(), Model{BaseURL: srv.URL, Model: "x", Stream: true}, "", []ChatMessage{{Role: "user", Content: "x"}}, nil, func(string) {})
	if e == nil {
		t.Fatal("missing finish accepted")
	}
}
func TestDataDirExclusiveProcess(t *testing.T) {
	if root := os.Getenv("STUDIO_TEST_LOCK_ROOT"); root != "" {
		r, e := acquireDataDir(root)
		if e != nil {
			os.Exit(17)
		}
		r()
		os.Exit(0)
	}
	root := t.TempDir()
	release, e := acquireDataDir(root)
	if e != nil {
		t.Fatal(e)
	}
	child := func() error {
		cmd := exec.Command(os.Args[0], "-test.run=^TestDataDirExclusiveProcess$")
		cmd.Env = append(os.Environ(), "STUDIO_TEST_LOCK_ROOT="+root)
		return cmd.Run()
	}
	err := child()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 17 {
		release()
		t.Fatalf("second writer not rejected: %v", err)
	}
	release()
	if e = child(); e != nil {
		t.Fatal("lock not released", e)
	}
}

func TestModelWaitConfig(t *testing.T) {
	first, idle := modelWaitLimits(Model{})
	if first != 300*time.Second || idle != 120*time.Second {
		t.Fatal(first, idle)
	}
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	var m Model
	if e = json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"name": "slow", "model": "test", "baseURL": "http://localhost:9999/v1", "context": 65536, "firstWaitSeconds": 900, "idleWaitSeconds": 300}, 200), &m); e != nil {
		t.Fatal(e)
	}
	first, idle = modelWaitLimits(m)
	if first != 900*time.Second || idle != 300*time.Second {
		t.Fatal(m, first, idle)
	}
	request(t, c, "POST", "/api/config/models", map[string]any{"name": "bad", "model": "test", "baseURL": "http://localhost:9999/v1", "firstWaitSeconds": 1}, 400)
	restored, e := NewCore(c.root)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	if restored.models[m.ID].FirstWaitSeconds != 900 {
		t.Fatal("not persisted")
	}
}

func TestHistoryReaderCompactionAndIsolation(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	other := workflowSession(t, c)
	text := "医院编号000123，金额0.000001，" + strings.Repeat("中文原文", 1000)
	original := []ChatMessage{{Role: "user", Content: text, Reasoning: "PRIVATE_REASONING", ResponseItems: []json.RawMessage{json.RawMessage(`{"hidden":"PRIVATE_WIRE"}`)}}, {Role: "assistant", Content: "old", ToolCalls: []ToolCall{testCall("prior", "read_file", `{"path":"foo"}`)}}, {Role: "tool", Content: "original tool output", ToolCallID: "prior"}, {Role: "user", Content: "continue"}}
	session := c.sessions[s.ID]
	session.History = append([]ChatMessage(nil), original...)
	m := Model{ID: "m", Model: "test", BaseURL: "http://localhost:9999", Context: 32768}
	session.Checkpoint = &ConversationCheckpoint{Through: 3, Digest: checkpointDigest(original[:3]), Model: checkpointModel(m), Summary: "lossy summary"}
	c.sessions[other.ID].History = []ChatMessage{{Role: "user", Content: "OTHER_CHAT_SECRET"}}
	// The compacted view must point at exact history and omit the old raw content.
	view, _, e := c.compactHistory(context.Background(), s.ID, m, "", "system", original, session.Checkpoint, []map[string]any{historyReadDefinition()})
	if e != nil || !strings.Contains(view[0].Content, "read_session_history") || strings.Contains(view[0].Content, "000123") {
		t.Fatal(e, view)
	}
	call := testCall("active", "read_session_history", `{"index":1,"chars":500}`)
	session.History = append(session.History, ChatMessage{Role: "assistant", ToolCalls: []ToolCall{call}}, ChatMessage{Role: "tool", ToolCallID: "active", Content: "PENDING_SECRET"})
	var joined strings.Builder
	for offset := 0; ; {
		call.Function.Arguments = fmt.Sprintf(`{"index":1,"chars":500,"char_offset":%d}`, offset)
		result, e := c.readSessionHistory(s.ID, call)
		if e != nil {
			t.Fatal(e)
		}
		if strings.Contains(result, "PRIVATE_") || strings.Contains(result, "OTHER_CHAT_SECRET") {
			t.Fatal("private content leaked")
		}
		var p struct {
			Text string
			EOF  bool
			Next int `json:"next_char_offset"`
		}
		if e = json.Unmarshal([]byte(result), &p); e != nil {
			t.Fatal(e)
		}
		joined.WriteString(p.Text)
		if p.EOF {
			break
		}
		if p.Next <= offset {
			t.Fatal("non-increasing offset")
		}
		offset = p.Next
	}
	if joined.String() != text {
		t.Fatal("original text changed")
	}
	call.Function.Arguments = `{"index":3}`
	result, _, ev := c.executeRecorded(context.Background(), s.ID, s.Location.Directory, call, []map[string]any{historyReadDefinition()}, uid())
	if ev.Status != "finished" || !strings.Contains(result, "original tool output") {
		t.Fatal(result, ev)
	}
	call.Function.Arguments = `{"index":5}`
	if _, e = c.readSessionHistory(s.ID, call); e == nil {
		t.Fatal("in-flight batch exposed")
	}
	call.Function.Arguments = `{}`
	result, e = c.readSessionHistory(s.ID, call)
	if e != nil || strings.Contains(result, "PENDING_SECRET") || strings.Contains(result, "OTHER_CHAT_SECRET") {
		t.Fatal(result, e)
	}
}
