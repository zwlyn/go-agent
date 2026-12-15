package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const browserAXFixture = `{"nodes":[{"nodeId":"1","role":{"value":"RootWebArea"},"name":{"value":"Fixture"},"childIds":["2","3","5","6"]},{"nodeId":"2","backendDOMNodeId":22,"role":{"value":"button"},"name":{"value":"Save"}},{"nodeId":"3","backendDOMNodeId":33,"role":{"value":"textbox"},"name":{"value":"Name"},"value":{"value":"secret-field-value"},"childIds":["4"]},{"nodeId":"4","role":{"value":"StaticText"},"name":{"value":"secret-editable-child"}},{"nodeId":"5","role":{"value":"heading"},"name":{"value":"Profile"}},{"nodeId":"6","backendDOMNodeId":66,"role":{"value":"textbox"},"name":{"value":"Password"}}]}`

type browserFake struct {
	page        browserPage
	tree        string
	calls       []string
	info        elementCheck
	data        string
	node        int
	submitted   string
	block       bool
	captureArgs map[string]any
}

func (f *browserFake) Page(ctx context.Context) (browserPage, error) { return f.page, ctx.Err() }
func (f *browserFake) CDP(ctx context.Context, m string, args any) (json.RawMessage, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	f.calls = append(f.calls, m)
	raw := func(v any) (json.RawMessage, error) { b, e := json.Marshal(v); return b, e }
	a, _ := args.(map[string]any)
	switch m {
	case "Accessibility.getFullAXTree":
		return json.RawMessage(f.tree), nil
	case "Page.getFrameTree":
		return json.RawMessage(`{"frameTree":{"frame":{"id":"frame"}}}`), nil
	case "Page.createIsolatedWorld":
		return json.RawMessage(`{"executionContextId":1}`), nil
	case "DOM.resolveNode":
		f.node = a["backendNodeId"].(int)
		return json.RawMessage(`{"object":{"objectId":"obj"}}`), nil
	case "Runtime.callFunctionOn":
		v := f.info
		if f.node == 66 {
			v.Fillable = false
		}
		return raw(map[string]any{"result": map[string]any{"value": v}})
	case "Input.insertText":
		f.submitted = a["text"].(string)
	case "Input.dispatchMouseEvent":
		if f.block {
			return nil, errors.New("input failed")
		}
	case "Page.navigate":
		f.page.URL = a["url"].(string)
		f.page.Epoch++
	case "Page.reload":
		f.page.Epoch++
	case "Page.getNavigationHistory":
		return json.RawMessage(`{"currentIndex":1,"entries":[{"id":1,"url":"http://localhost:5173/old"},{"id":2,"url":"http://localhost:5173/"}]}`), nil
	case "Page.navigateToHistoryEntry":
		f.page.URL = "http://localhost:5173/old"
		f.page.Epoch++
	case "Page.captureScreenshot":
		f.captureArgs = a
		return raw(map[string]any{"data": f.data})
	case "Page.getLayoutMetrics":
		return json.RawMessage(`{"cssVisualViewport":{"clientWidth":800,"clientHeight":600},"cssContentSize":{"x":0,"y":0,"width":800,"height":3000}}`), nil
	}
	return json.RawMessage(`{}`), nil
}
func (f *browserFake) count(m string) int {
	n := 0
	for _, v := range f.calls {
		if v == m {
			n++
		}
	}
	return n
}
func browserTestEngine() (*browserAutomation, *browserFake) {
	f := &browserFake{page: browserPage{URL: "http://localhost:5173/", Title: "Fixture", Epoch: 1}, tree: browserAXFixture, info: elementCheck{OK: true, X: 100, Y: 80, Focused: true, Fillable: true}}
	return &browserAutomation{backend: f, bridge: "127.0.0.1:52184"}, f
}
func snapshotRef(t *testing.T, b *browserAutomation, backend int) string {
	t.Helper()
	r := b.action(context.Background(), browserAction{Action: "snapshot"})
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	for k, v := range b.refs {
		if v.Backend == backend {
			return k
		}
	}
	t.Fatal("missing ref", backend)
	return ""
}
func TestBrowserAccessibilitySnapshotPrivacyAndBound(t *testing.T) {
	var tree axTree
	if e := json.Unmarshal([]byte(browserAXFixture), &tree); e != nil {
		t.Fatal(e)
	}
	out, refs := axSnapshot(tree, "r")
	if len(refs) != 3 || !strings.Contains(out, "Profile") || !strings.Contains(out, "[editable; value omitted]") {
		t.Fatal(out, refs)
	}
	if strings.Contains(out, "secret-") {
		t.Fatal("editable contents exposed", out)
	}
	tree.Nodes[0].Children = nil
	for i := 0; i < 400; i++ {
		n := axNode{ID: strings.Repeat("x", i+1), Backend: 100 + i, Role: axValue{Value: "button"}, Name: axValue{Value: strings.Repeat("中文", 300)}}
		tree.Nodes = append(tree.Nodes, n)
		tree.Nodes[0].Children = append(tree.Nodes[0].Children, n.ID)
	}
	out, refs = axSnapshot(tree, "r")
	if len(out) > 13000 || !strings.Contains(out, "truncated") || len(refs) > 200 {
		t.Fatal("snapshot not bounded", len(out), len(refs))
	}
	out, refs = axSnapshotPage(tree, "page2", browserAction{Offset: 201, Interactive: true})
	if len(refs) == 0 || strings.Contains(out, "RootWebArea") {
		t.Fatal("paging failed", out)
	}
	for _, v := range refs {
		if v.Backend < 300 {
			t.Fatal("offset failed", v)
		}
	}
	var fixture axTree
	_ = json.Unmarshal([]byte(browserAXFixture), &fixture)
	out, refs = axSnapshotPage(fixture, "filtered", browserAction{Query: "Name", Interactive: true})
	if len(refs) != 1 || !strings.Contains(out, "Name") || strings.Contains(out, "Password") {
		t.Fatal("filter failed", out)
	}
}
func TestBrowserSnapshotClickFillAndStaleRefs(t *testing.T) {
	b, f := browserTestEngine()
	ctx := context.Background()
	ref := snapshotRef(t, b, 22)
	r := b.action(ctx, browserAction{Action: "click", Ref: ref})
	if r.Error != "" || f.count("Input.dispatchMouseEvent") != 2 {
		t.Fatal(r, f.calls)
	}
	r = b.action(ctx, browserAction{Action: "click", Ref: ref})
	if r.Error == "" || f.count("Input.dispatchMouseEvent") != 2 {
		t.Fatal("stale ref executed", r)
	}
	ref = snapshotRef(t, b, 22)
	f.page.Epoch++
	r = b.action(ctx, browserAction{Action: "click", Ref: ref})
	if r.Error == "" || f.count("Input.dispatchMouseEvent") != 2 {
		t.Fatal("navigation stale ref", r)
	}
	ref = snapshotRef(t, b, 22)
	f.tree = strings.Replace(browserAXFixture, "Save", "Delete", 1)
	r = b.action(ctx, browserAction{Action: "click", Ref: ref})
	if r.Error == "" || f.count("Input.dispatchMouseEvent") != 2 {
		t.Fatal("changed name accepted", r)
	}
	f.tree = browserAXFixture
	ref = snapshotRef(t, b, 22)
	f.info.OK = false
	r = b.action(ctx, browserAction{Action: "click", Ref: ref})
	if r.Error == "" || f.count("Input.dispatchMouseEvent") != 2 {
		t.Fatal("occluded target accepted", r)
	}
	f.info.OK = true
	ref = snapshotRef(t, b, 33)
	r = b.action(ctx, browserAction{Action: "fill", Ref: ref, Text: "中文 Alice"})
	if r.Error != "" || f.submitted != "中文 Alice" || f.count("Input.insertText") != 1 || f.count("DOM.focus") != 1 {
		t.Fatal(r, f.calls)
	}
	ref = snapshotRef(t, b, 66)
	r = b.action(ctx, browserAction{Action: "fill", Ref: ref, Text: "password"})
	if r.Error == "" || f.count("Input.insertText") != 1 {
		t.Fatal("password accepted", r)
	}
	ref = snapshotRef(t, b, 33)
	f.info.Focused = false
	r = b.action(ctx, browserAction{Action: "fill", Ref: ref, Text: "unexpected"})
	if r.Error == "" || f.count("Input.insertText") != 1 {
		t.Fatal("focus mismatch accepted", r)
	}
}
func TestBrowserNavigationScrollScreenshot(t *testing.T) {
	b, f := browserTestEngine()
	ctx := context.Background()
	ref := snapshotRef(t, b, 22)
	r := b.action(ctx, browserAction{Action: "navigate", URL: "http://localhost:5173/next"})
	if r.Error != "" || r.URL != "http://localhost:5173/next" {
		t.Fatal(r)
	}
	if b.action(ctx, browserAction{Action: "click", Ref: ref}).Error == "" {
		t.Fatal("retained previous navigation ref")
	}
	if b.action(ctx, browserAction{Action: "navigate", URL: "http://localhost:052184/"}).Error == "" {
		t.Fatal("studio port alias accepted")
	}
	r = b.action(ctx, browserAction{Action: "back"})
	if r.Error != "" || !strings.HasSuffix(r.URL, "/old") {
		t.Fatal(r)
	}
	if r = b.action(ctx, browserAction{Action: "reload"}); r.Error != "" {
		t.Fatal(r)
	}
	if r = b.action(ctx, browserAction{Action: "scroll", Delta: 500}); r.Error != "" {
		t.Fatal(r)
	}
	f.data = "fixture"
	if r = b.action(ctx, browserAction{Action: "screenshot"}); r.Error != "" || r.Image != "fixture" {
		t.Fatal(r)
	}
}
func browserMockPipe(t *testing.T, reply func(browserAction) browserReply) (*browserPipe, *atomic.Int32) {
	t.Helper()
	inputRead, inputWrite := io.Pipe()
	outputRead, outputWrite := io.Pipe()
	var count atomic.Int32
	kill := func() { inputRead.Close(); inputWrite.Close(); outputRead.Close(); outputWrite.Close() }
	p := newBrowserPipe(inputWrite, outputRead, kill)
	t.Cleanup(kill)
	go func() {
		sc := bufio.NewScanner(inputRead)
		enc := json.NewEncoder(outputWrite)
		for sc.Scan() {
			var a browserAction
			if json.Unmarshal(sc.Bytes(), &a) != nil {
				return
			}
			count.Add(1)
			if enc.Encode(reply(a)) != nil {
				return
			}
		}
	}()
	return p, &count
}
func TestBrowserPipeCancellationDoesNotReplay(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var killed atomic.Bool
	kill := func() { killed.Store(true); inR.Close(); inW.Close(); outR.Close(); outW.Close() }
	defer kill()
	p := newBrowserPipe(inW, outR, kill)
	got := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(inR)
		if sc.Scan() {
			close(got)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, e := p.request(ctx, browserAction{Action: "click"}); done <- e }()
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("no command")
	}
	cancel()
	select {
	case e := <-done:
		if e == nil || !killed.Load() {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel blocked")
	}
}
func TestBrowserToolApprovalIsolationAndNativeImage(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	other := workflowSession(t, c)
	var jpegBuf bytes.Buffer
	if e = jpeg.Encode(&jpegBuf, image.NewRGBA(image.Rect(0, 0, 12, 8)), nil); e != nil {
		t.Fatal(e)
	}
	pic := base64.StdEncoding.EncodeToString(jpegBuf.Bytes())
	p, count := browserMockPipe(t, func(a browserAction) browserReply {
		r := browserReply{URL: "http://localhost:5173/", Title: "Fixture"}
		if a.Action == "screenshot" {
			r.Image = pic
		} else {
			r.Text = "e1 button Save"
		}
		return r
	})
	id := uid()
	manual := uid()
	foreign := uid()
	c.browserManager = &browserWindows{windows: map[string]*browserWindow{id: {ID: id, Owner: s.ID, Agent: true, pipe: p, URL: "http://localhost:5173/"}, manual: {ID: manual, Owner: s.ID}, foreign: {ID: foreign, Owner: other.ID, Agent: true, pipe: p}}}
	c.browserHost = "127.0.0.1:52184"
	call := func(a browserAction, ev *ToolEvidence) string {
		b, _ := json.Marshal(a)
		r, _ := c.executeWithEvidence(context.Background(), s.ID, s.Location.Directory, testCall("c1", "browser", string(b)), ev)
		return r
	}
	if r := call(browserAction{Action: "list"}, nil); !strings.Contains(r, id) || strings.Contains(r, manual) || strings.Contains(r, foreign) {
		t.Fatal("isolation", r)
	}
	for _, target := range []string{manual, foreign} {
		if r := call(browserAction{Action: "snapshot", ID: target}, nil); !strings.HasPrefix(r, "ERROR:") {
			t.Fatal(r)
		}
	}
	do := func(a browserAction, approve bool, ev *ToolEvidence) string {
		t.Helper()
		done := make(chan string, 1)
		go func() { done <- call(a, ev) }()
		waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.pendingPermissions()) > 0 })
		c.mu.Lock()
		for _, perm := range c.pendingPermissions() {
			if perm.SessionID == s.ID {
				resolveTestPermission(c, perm, approve)
				break
			}
		}
		c.mu.Unlock()
		select {
		case r := <-done:
			return r
		case <-time.After(2 * time.Second):
			t.Fatal("tool stuck")
			return ""
		}
	}
	if r := do(browserAction{Action: "snapshot", ID: id}, false, nil); !strings.Contains(r, "拒绝") || count.Load() != 0 {
		t.Fatal(r, count.Load())
	}
	if r := do(browserAction{Action: "snapshot", ID: id}, true, nil); !strings.Contains(r, "e1 button Save") || count.Load() != 1 {
		t.Fatal(r, count.Load())
	}
	if r := do(browserAction{Action: "console", ID: id}, false, nil); !strings.Contains(r, "拒绝") || count.Load() != 1 {
		t.Fatal(r, count.Load())
	}
	ev := &ToolEvidence{}
	if r := do(browserAction{Action: "screenshot", ID: id}, true, ev); !strings.Contains(r, "原生图片") || len(ev.images) != 1 || ev.images[0].Data != pic || ev.images[0].MIME != "image/jpeg" {
		t.Fatal(r, ev.images)
	}
	if count.Load() != 2 {
		t.Fatal(count.Load())
	}
	request(t, c, "POST", "/api/session/"+s.ID+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	for _, action := range []browserAction{{Action: "snapshot", ID: id}, {Action: "click", ID: id, Ref: "e1"}, {Action: "console", ID: id}, {Action: "navigate", ID: id, URL: "https://example.org/"}} {
		done := make(chan string, 1)
		go func() { done <- call(action, nil) }()
		select {
		case result := <-done:
			if strings.HasPrefix(result, "ERROR:") || strings.Contains(result, "用户拒绝") {
				t.Fatal(result)
			}
		case <-time.After(time.Second):
			c.permissions.CancelSession(s.ID)
			<-done
			t.Fatal("full access browser prompted", action.Action)
		}
	}
	if count.Load() != 6 || len(c.permissions.List(s.ID)) != 0 {
		t.Fatal("browser full access count", count.Load())
	}
	for _, target := range []string{manual, foreign} {
		if r := call(browserAction{Action: "snapshot", ID: target}, nil); !strings.HasPrefix(r, "ERROR:") {
			t.Fatal(r)
		}
	}
	h := []ChatMessage{{Role: "user", Content: "capture"}, {Role: "assistant", ToolCalls: []ToolCall{testCall("c1", "browser", `{"action":"screenshot"}`)}}, {Role: "tool", ToolCallID: "c1", Content: "screenshot", Images: ev.images}}
	chat, e := chatWire(h, true)
	if e != nil {
		t.Fatal(e)
	}
	resp, _ := responseInput(h)
	anth, _, e := anthropicInput(h)
	if e != nil {
		t.Fatal(e)
	}
	for _, wire := range []any{chat, resp, anth} {
		raw, e := json.Marshal(wire)
		if e != nil || !bytes.Contains(raw, []byte(pic)) {
			t.Fatal("screenshot missing from provider wire", e)
		}
	}
	c.mu.Lock()
	c.sessions[s.ID].PermissionMode = modeRead
	c.mu.Unlock()
	if r := call(browserAction{Action: "snapshot", ID: id}, nil); !strings.Contains(r, "只读") {
		t.Fatal(r)
	}
	if count.Load() != 6 {
		t.Fatal("read-only call reached browser")
	}
}
