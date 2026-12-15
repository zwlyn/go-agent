package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserDiagnosticsLifecyclePrivacy(t *testing.T) {
	d := &browserDiagnostics{}
	ev := func(name, raw string) { d.event(name, []byte(raw), 7) }
	ev("Runtime.consoleAPICalled", `{"type":"error","args":[{"type":"string","value":"Vue failed"},{"type":"object","description":"SECRET_OBJECT","value":{"secret":"SECRET_OBJECT"}}],"stackTrace":{"callFrames":[{"url":"https://host/app.js?token=SECRET_QUERY","lineNumber":10}]}}`)
	ev("Runtime.exceptionThrown", `{"exceptionDetails":{"text":"Uncaught","exception":{"description":"TypeError: null"},"url":"https://host/app.js#SECRET_HASH","lineNumber":12}}`)
	ev("Log.entryAdded", `{"entry":{"level":"warning","text":"CSP blocked","url":"https://host/"}}`)
	ev("Network.requestWillBeSent", `{"requestId":"a","timestamp":1,"type":"XHR","request":{"url":"https://user:pass@host/api?token=SECRET_QUERY#SECRET_HASH","method":"POST","headers":{"Authorization":"SECRET_HEADER"},"postData":"SECRET_BODY"}}`)
	ev("Network.requestWillBeSent", `{"requestId":"a","timestamp":1.1,"type":"XHR","redirectResponse":{"status":302},"request":{"url":"https://host/next","method":"GET"}}`)
	ev("Network.responseReceived", `{"requestId":"a","timestamp":1.2,"type":"XHR","response":{"status":500,"headers":{"Set-Cookie":"SECRET_COOKIE"}}}`)
	ev("Network.loadingFinished", `{"requestId":"a","timestamp":1.3}`)
	ev("Network.requestWillBeSent", `{"requestId":"b","timestamp":2,"request":{"url":"https://host/fail","method":"GET"}}`)
	ev("Network.loadingFailed", `{"requestId":"b","timestamp":2.1,"errorText":"net::ERR_CONNECTION_REFUSED"}`)
	ev("Network.requestWillBeSent", `{"requestId":"c","request":{"url":"https://host/canceled","method":"GET"}}`)
	ev("Network.loadingFailed", `{"requestId":"c","canceled":true,"errorText":"net::ERR_ABORTED"}`)
	console := d.report(browserAction{Action: "console", ErrorsOnly: true})
	network := d.report(browserAction{Action: "network", ErrorsOnly: true})
	for _, secret := range []string{"SECRET_", "user:pass"} {
		if strings.Contains(console+network, secret) {
			t.Fatal("leaked", secret)
		}
	}
	for _, want := range []string{"Vue failed", "TypeError", "app.js", "\"line\":11"} {
		if !strings.Contains(console, want) {
			t.Fatal(console, want)
		}
	}
	for _, want := range []string{"\"status\":500", "\"state\":\"finished\"", "\"duration_ms\":200", "ERR_CONNECTION_REFUSED"} {
		if !strings.Contains(network, want) {
			t.Fatal(network, want)
		}
	}
	if strings.Contains(network, "canceled") || strings.Contains(network, "302") {
		t.Fatal("error filter", network)
	}
	all := d.report(browserAction{Action: "network", Query: "302"})
	if !strings.Contains(all, "redirect") || !strings.Contains(all, "https://host/api") {
		t.Fatal(all)
	}
	for i := 0; i < 300; i++ {
		ev("Runtime.consoleAPICalled", fmt.Sprintf(`{"type":"log","args":[{"type":"string","value":"%d %s"}]}`, i, strings.Repeat("中", 300)))
	}
	if len(d.console) != browserDiagnosticCap || d.dropped == 0 {
		t.Fatal("unbounded retention")
	}
	report := d.report(browserAction{Action: "console", Limit: 100})
	if len(report) > 12000 || !strings.Contains(report, `"more":true`) {
		t.Fatal("unbounded report", len(report))
	}
	var data struct {
		Next    int                 `json:"next_offset"`
		Records []browserDiagnostic `json:"records"`
	}
	if e := json.Unmarshal([]byte(report), &data); e != nil || data.Next == 0 {
		t.Fatal(e, data)
	}
	second := d.report(browserAction{Action: "console", Offset: data.Next, Limit: 1})
	if strings.Contains(second, fmt.Sprintf(`"seq":%d,`, data.Records[0].Seq)) {
		t.Fatal("offset repeated first record")
	}
}

type diagnosticFake struct {
	*browserFake
	d      browserDiagnostics
	probes int
}

func (f *diagnosticFake) Diagnostics(a browserAction) (string, error) { return f.d.report(a), nil }
func (f *diagnosticFake) CDP(ctx context.Context, m string, args any) (json.RawMessage, error) {
	if m == "Accessibility.getFullAXTree" {
		f.probes++
		if f.probes >= 2 {
			f.tree = strings.Replace(browserAXFixture, "Profile", "Saved", 1)
		}
	}
	return f.browserFake.CDP(ctx, m, args)
}
func TestBrowserWaitAndDiagnosticsWithoutReady(t *testing.T) {
	b, f := browserTestEngine()
	df := &diagnosticFake{browserFake: f}
	b.backend = df
	ctx := context.Background()
	r := b.action(ctx, browserAction{Action: "wait", Condition: "text", Query: "Saved", TimeoutMS: 1000})
	if r.Error != "" || !strings.Contains(r.Text, "wait: met") || df.probes < 2 {
		t.Fatal(r, df.probes)
	}
	r = b.action(ctx, browserAction{Action: "wait", Condition: "element", Query: "Name", TimeoutMS: 100})
	if !strings.Contains(r.Text, "wait: met") {
		t.Fatal(r)
	}
	r = b.action(ctx, browserAction{Action: "wait", Condition: "text", Query: "secret-editable-child", TimeoutMS: 100})
	if r.Error != "" || !strings.Contains(r.Text, "not_met") {
		t.Fatal(r)
	}
	r = b.action(ctx, browserAction{Action: "wait", Condition: "text_gone", Query: "Profile", TimeoutMS: 100})
	if !strings.Contains(r.Text, "wait: met") {
		t.Fatal(r)
	}
	f.page.Failed = true
	r = b.action(ctx, browserAction{Action: "status"})
	if r.Error != "" || !strings.Contains(r.Text, "navigation failed") {
		t.Fatal(r)
	}
	f.page.Failed = false
	f.page.Loading = true
	r = b.action(ctx, browserAction{Action: "wait", Condition: "loaded", TimeoutMS: 100})
	if r.Error != "" || !strings.Contains(r.Text, "observed=false") {
		t.Fatal(r)
	}
	df.d.event("Runtime.consoleAPICalled", []byte(`{"type":"error","args":[{"type":"string","value":"during loading"}]}`), 1)
	r = b.action(ctx, browserAction{Action: "console", ErrorsOnly: true})
	if r.Error != "" || !strings.Contains(r.Text, "during loading") {
		t.Fatal(r)
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	r = b.action(c, browserAction{Action: "wait", Condition: "loaded"})
	if r.Error == "" {
		t.Fatal("cancel ignored")
	}
	for _, a := range []browserAction{{Action: "wait", Condition: "text"}, {Action: "wait", Condition: "loaded", TimeoutMS: 16000}, {Action: "network", Limit: -1}} {
		a.ID = uid()
		if validateBrowserAction(a, "127.0.0.1:1") == nil {
			t.Fatal("invalid accepted", a)
		}
	}
}
func TestBrowserSnapshotControlState(t *testing.T) {
	b, f := browserTestEngine()
	f.tree = strings.Replace(browserAXFixture, `"role":{"value":"button"},"name":{"value":"Save"}`, `"role":{"value":"checkbox"},"name":{"value":"Save"},"properties":[{"name":"checked","value":{"value":"false"}}]`, 1)
	ref := snapshotRef(t, b, 22)
	if b.refs[ref].State != "checked=false" {
		t.Fatal(b.refs[ref])
	}
	f.tree = strings.Replace(f.tree, `"value":"false"`, `"value":"true"`, 1)
	r := b.action(context.Background(), browserAction{Action: "click", Ref: ref})
	if r.Error == "" || f.count("Input.dispatchMouseEvent") != 0 {
		t.Fatal("stale control state", r)
	}
}
func TestBrowserDiagnosticsUserRouteIsolation(t *testing.T) {
	c := &Core{sessions: map[string]*Session{"owner": {}, "other": {}}}
	id := uid()
	manual := uid()
	p, count := browserMockPipe(t, func(a browserAction) browserReply { return browserReply{Text: `{"records":[],"matched":0}`} })
	b := &bridge{core: c}
	b.browser.windows = map[string]*browserWindow{id: {ID: id, Owner: "owner", Agent: true, pipe: p}, manual: {ID: manual, Owner: "owner"}}
	for _, v := range []struct {
		owner, id, action string
		code              int
	}{{"other", id, "console", 404}, {"owner", manual, "console", 404}, {"owner", id, "click", 400}, {"owner", id, "network", 200}} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/studio/browser/"+v.owner+"/diagnostics", strings.NewReader(fmt.Sprintf(`{"action":%q,"id":%q}`, v.action, v.id)))
		if !b.browserRoute(w, r) || w.Code != v.code {
			t.Fatal(v, w.Code, w.Body.String())
		}
	}
	if count.Load() != 1 {
		t.Fatal("unexpected IPC", count.Load())
	}
}

func TestBrowserFullPageScreenshotBudget(t *testing.T) {
	b, f := browserTestEngine()
	f.data = "fixture"
	r := b.action(context.Background(), browserAction{Action: "screenshot", FullPage: true})
	if r.Error != "" || r.Image != "fixture" || f.captureArgs["captureBeyondViewport"] != true {
		t.Fatal(r, f.captureArgs)
	}
	clip := f.captureArgs["clip"].(map[string]any)
	if clip["height"] != float64(3000) || clip["scale"] != float64(1) {
		t.Fatal(clip)
	}
	clip, e := browserFullPageClip(0, 0, 800, 12000)
	if e != nil || clip["scale"].(float64) > 4096.0/12000 {
		t.Fatal(clip, e)
	}
	if _, e = browserFullPageClip(0, 0, 2000, 12000); e == nil {
		t.Fatal("huge compositor accepted")
	}
}
