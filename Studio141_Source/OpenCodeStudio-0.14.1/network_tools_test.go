package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

type networkRoundTrip func(*http.Request) (*http.Response, error)

func (f networkRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func networkFixture(status int, content string, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {content}}, Body: io.NopCloser(strings.NewReader(body))}
}
func TestNetworkPublicURLs(t *testing.T) {
	for _, s := range []string{"file:///tmp/x", "http://127.0.0.1", "http://localhost", "http://169.254.169.254", "http://10.0.0.1", "http://[::ffff:127.0.0.1]", "http://100.64.0.1", "http://192.168.1.1", "http://[fc00::1]", "http://user:pass@example.com", "http://example.com:8080", "http://[fe80::1%25eth0]"} {
		if _, e := publicURL(s); e == nil {
			t.Fatal("allowed", s)
		}
	}
	for _, s := range []string{"192.0.2.1", "198.18.0.1", "64:ff9b::a00:1", "::1", "0.0.0.0"} {
		if publicIP(netip.MustParseAddr(s)) {
			t.Fatal(s)
		}
	}
	if _, e := publicURL("https://example.com/page#test"); e != nil {
		t.Fatal(e)
	}
	if _, e := publicDial(context.Background(), "tcp", "127.0.0.1:80"); e == nil {
		t.Fatal("dialed private IP")
	}
}
func TestNetworkFetchApprovalAndRedirect(t *testing.T) {
	var calls int
	cl := &http.Client{Transport: networkRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			v := networkFixture(302, "text/html", "")
			v.Header.Set("Location", "https://example.org/next")
			return v, nil
		}
		return networkFixture(200, "text/html; charset=utf-8", "<h1>真实 &amp; 文本</h1><script>secret()</script>"), nil
	}), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var approved []string
	out, e := fetchPage(context.Background(), cl, "https://example.com/", "text", func(u string) bool { approved = append(approved, u); return true })
	if e != nil || calls != 2 || len(approved) != 2 || !strings.Contains(out, "真实 & 文本") || strings.Contains(out, "secret()") || !strings.Contains(out, "https://example.org/next") {
		t.Fatal(out, e, approved, calls)
	}
	calls = 0
	_, e = fetchPage(context.Background(), cl, "https://example.com/", "text", func(u string) bool { return strings.Contains(u, "example.com") })
	if e != errNetworkDenied || calls != 1 {
		t.Fatal(e, calls)
	}
	calls = 0
	_, e = fetchPage(context.Background(), cl, "http://127.0.0.1/", "text", func(string) bool { t.Fatal("asked for blocked URL"); return true })
	if e == nil || calls != 0 {
		t.Fatal(e, calls)
	}
	if _, e = networkBody(networkFixture(200, "text/plain", strings.Repeat("x", 1025)), 1024); e == nil {
		t.Fatal("oversize allowed")
	}
}
func TestNetworkExaJSONAndSSE(t *testing.T) {
	t.Setenv("EXA_API_KEY", "")
	body := `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"Title: Example\nURL: https://example.com\nText: actual result"}]}}`
	for _, s := range []string{body, "data: {\"id\":2,\"result\":{}}\n\ndata: " + body + "\n\n"} {
		if out, e := parseExa([]byte(s)); e != nil || !strings.Contains(out, "actual result") {
			t.Fatal(out, e)
		}
	}
	if _, e := parseExa([]byte(`{"id":1,"result":{"isError":true}}`)); e == nil {
		t.Fatal("tool error accepted")
	}
	cl := &http.Client{Transport: networkRoundTrip(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Host != "mcp.exa.ai" || r.Method != "POST" || !strings.Contains(string(b), "web_search_exa") || !strings.Contains(string(b), "测试搜索") {
			t.Fatal(r.URL, string(b))
		}
		return networkFixture(200, "text/event-stream", "data: "+body+"\n\n"), nil
	})}
	if v, e := searchExa(context.Background(), cl, "测试搜索"); e != nil || !strings.Contains(v, "https://example.com") {
		t.Fatal(v, e)
	}
}
func fixtureWeather(t *testing.T, calls *atomic.Int32) *http.Client {
	return &http.Client{Transport: networkRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Host == "geocoding-api.open-meteo.com" {
			if r.URL.Query().Get("name") != "德清" {
				t.Error(r.URL)
			}
			return networkFixture(200, "application/json", `{"results":[{"name":"德清","admin1":"浙江","country":"中国","latitude":30.5,"longitude":120.1},{"name":"德清","admin1":"其他","country":"中国","latitude":20,"longitude":110}]}`), nil
		}
		if r.URL.Host != "api.open-meteo.com" || r.URL.Query().Get("latitude") != "30.5" || r.URL.Query().Get("timezone") != "auto" {
			t.Error(r.URL)
		}
		return networkFixture(200, "application/json", `{"timezone":"Asia/Shanghai","current":{"time":"2026-12-14T09:00","temperature_2m":12.5,"weather_code":3},"current_units":{"temperature_2m":"°C"},"daily":{"time":["2026-12-14"],"temperature_2m_max":[15]}}`), nil
	})}
}
func TestNetworkWeatherDisambiguation(t *testing.T) {
	var calls atomic.Int32
	cl := fixtureWeather(t, &calls)
	out, e := getWeather(context.Background(), cl, "德清", "")
	if e != nil || calls.Load() != 1 || !strings.Contains(out, "ambiguous") {
		t.Fatal(out, e, calls.Load())
	}
	out, e = getWeather(context.Background(), cl, "德清", "浙江")
	if e != nil || calls.Load() != 3 || !strings.Contains(out, "12.5") || !strings.Contains(out, "Asia/Shanghai") {
		t.Fatal(out, e, calls.Load())
	}
}
func TestNetworkDisabledAndDenied(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	off := false
	c.preferences.NetworkTools = &off
	call := testCall("weather", "get_weather", `{"city":"德清","region":"浙江"}`)
	if e := validateAdvertisedCall(call, runtimeTools(modeRead, false, 65536, false)); e == nil {
		t.Fatal("disabled tool advertised")
	}
	if r, _ := c.execute(context.Background(), s.ID, s.Location.Directory, call); !strings.Contains(r, "关闭") {
		t.Fatal(r)
	}
	c.preferences.NetworkTools = nil
	c.sessions[s.ID].PermissionMode = modeRead
	done := make(chan string, 1)
	go func() { r, _ := c.execute(context.Background(), s.ID, s.Location.Directory, call); done <- r }()
	var pid string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for k, p := range c.pendingPermissions() {
			if p.Action == "get_weather" {
				pid = k
				return true
			}
		}
		return false
	})
	request(t, c, "POST", "/api/session/"+s.ID+"/permission/"+pid+"/reply", map[string]string{"decision": "reject"}, 200)
	if r := <-done; !strings.HasPrefix(r, "用户拒绝") {
		t.Fatal(r)
	}
}
func TestNetworkResponsesWeatherLoop(t *testing.T) {
	var rounds, calls atomic.Int32
	old := networkServiceHTTP
	networkServiceHTTP = fixtureWeather(t, &calls)
	defer func() { networkServiceHTTP = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []map[string]any `json:"input"`
			Tools []map[string]any `json:"tools"`
		}
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
			t.Error(e)
		}
		w.Header().Set("Content-Type", "application/json")
		switch rounds.Add(1) {
		case 1:
			found := false
			for _, v := range req.Tools {
				if v["name"] == "get_weather" {
					found = true
				}
			}
			if !found {
				t.Error("weather tool not sent")
			}
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"function_call","id":"fc_weather","call_id":"weather_call","name":"get_weather","arguments":"{\"city\":\"德清\",\"region\":\"浙江\"}","status":"completed"}]}`)
		case 2:
			found := false
			for _, v := range req.Input {
				if v["type"] == "function_call_output" && v["call_id"] == "weather_call" && strings.Contains(fmt.Sprint(v["output"]), "12.5") {
					found = true
				}
			}
			if !found {
				t.Error("missing real weather tool result", req.Input)
			}
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"天气测试完成"}]}]}`)
		default:
			t.Error("unexpected round")
		}
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"baseURL": srv.URL, "model": "test", "protocol": "responses", "context": 65536}, 200), &m)
	s := workflowSession(t, c)
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "浙江德清天气"}, 200)
	var pid string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for k, p := range c.pendingPermissions() {
			if p.Action == "get_weather" {
				pid = k
				return true
			}
		}
		return false
	})
	if calls.Load() != 0 {
		t.Fatal("network before approval")
	}
	request(t, c, "POST", base+"/permission/"+pid+"/reply", map[string]string{"decision": "once"}, 200)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
	if rounds.Load() != 2 || calls.Load() != 2 {
		t.Fatal(rounds.Load(), calls.Load())
	}
}
