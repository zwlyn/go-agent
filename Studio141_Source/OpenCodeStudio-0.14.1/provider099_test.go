package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type providerTestTransport func(*http.Request) (*http.Response, error)

func (f providerTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Preserve official endpoint and auth selection while routing requests to a controlled HTTP server.
func fakeOfficialProvider(t *testing.T, host string, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	u, _ := url.Parse(srv.URL)
	old := providerHTTP
	providerHTTP = &http.Client{Transport: providerTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != host {
			t.Errorf("unexpected provider host %s", r.URL.Host)
			return nil, fmt.Errorf("unexpected host")
		}
		clone := r.Clone(r.Context())
		clone.URL.Scheme = u.Scheme
		clone.URL.Host = u.Host
		clone.Host = u.Host
		return srv.Client().Transport.RoundTrip(clone)
	}), CheckRedirect: old.CheckRedirect}
	t.Cleanup(func() { providerHTTP = old; srv.Close() })
}
func TestProviderRegistryOfficialValidation(t *testing.T) {
	for _, p := range providerProfiles {
		if p.ID == "compatible" {
			continue
		}
		m := Model{Provider: p.ID, BaseURL: p.BaseURL, Protocol: p.Protocol, Model: "test", Context: 65536}
		if e := validModel(m); e != nil {
			t.Fatal(p.ID, e)
		}
		m.BaseURL = "https://wrong.example/v1"
		if validModel(m) == nil {
			t.Fatal("foreign endpoint accepted", p.ID)
		}
	}
	m := Model{Provider: "openai", BaseURL: "https://api.openai.com/v1", Protocol: protocolResponses, Model: "gpt-4.1", Context: 65536, ReasoningEffort: "high"}
	if validModel(m) == nil {
		t.Fatal("unsupported reasoning accepted")
	}
	m.ReasoningEffort = ""
	if info := lookupModelInfo(m); info == nil || !info.Vision || !info.PDF || info.Reasoning || !info.Tools {
		t.Fatal(info)
	}
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, _, e = c.modelKey(m, "", false); e == nil {
		t.Fatal("official key missing accepted")
	}
}
func TestOpenAIProviderReasoningRoundTrip(t *testing.T) {
	n := 0
	fakeOfficialProvider(t, "api.openai.com", func(w http.ResponseWriter, r *http.Request) {
		n++
		if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer fake-key" {
			t.Error("wrong OpenAI auth/path")
		}
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		b, _ := json.Marshal(req)
		s := string(b)
		if req["store"] != false || req["max_output_tokens"] != float64(8192) || !strings.Contains(s, `"reasoning":{"effort":"high"}`) || !strings.Contains(s, "reasoning.encrypted_content") {
			t.Error(s)
		}
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"reasoning","id":"rs_test","encrypted_content":"opaque-test","summary":[]},{"type":"function_call","id":"fc_test","call_id":"call_test","name":"studio_probe","arguments":"{\"value\":\"studio-ok\"}","status":"completed"}]}`)
		} else {
			if !strings.Contains(s, "opaque-test") || !strings.Contains(s, `"call_id":"call_test"`) || !strings.Contains(s, "function_call_output") {
				t.Error("lost reasoning or tool result", s)
			}
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}`)
		}
	})
	m := Model{Provider: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-5.5", Protocol: protocolResponses, MaxOutput: 8192, Context: 65536, ReasoningEffort: "high"}
	history := []ChatMessage{{Role: "user", Content: "test"}}
	tools := []map[string]any{toolDef("studio_probe", "test", map[string]any{"value": str}, "value")}
	out, _, e := completeWithTools(context.Background(), m, "fake-key", history, tools, func(string) {})
	if e != nil || len(out.ToolCalls) != 1 {
		t.Fatal(out, e)
	}
	history = append(history, out, ChatMessage{Role: "tool", ToolCallID: "call_test", Content: "studio-ok"})
	out, _, e = completeWithTools(context.Background(), m, "fake-key", history, tools, func(string) {})
	if e != nil || out.Content != "OK" || n != 2 {
		t.Fatal(out, e, n)
	}
	changed := m
	changed.Model = "other"
	v := providerHistory(changed, history)
	if len(v[1].ResponseItems) > 0 {
		t.Fatal("opaque reasoning leaked across model")
	}
}
func TestDeepSeekProviderReasoningToolRoundTrip(t *testing.T) {
	n := 0
	fakeOfficialProvider(t, "api.deepseek.com", func(w http.ResponseWriter, r *http.Request) {
		n++
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer fake-ds" {
			t.Error("wrong DeepSeek auth/path")
		}
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		b, _ := json.Marshal(req)
		s := string(b)
		if req["max_tokens"] != float64(4096) || req["max_completion_tokens"] != nil || req["reasoning_effort"] != "high" || !strings.Contains(s, `"thinking":{"type":"enabled"}`) {
			t.Error(s)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"reason-a\"}}]}\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"ds_call","type":"function","function":{"name":"studio_probe","arguments":"{\"value\":\"studio-ok\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		} else {
			if !strings.Contains(s, `"reasoning_content":"reason-a"`) || !strings.Contains(s, `"tool_call_id":"ds_call"`) || strings.Contains(s, "wire_source") {
				t.Error("lost reasoning or tool result", s)
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"OK"},"finish_reason":"stop"}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	m := Model{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-test", Protocol: protocolChat, Stream: true, MaxOutput: 4096, Context: 65536, ReasoningEffort: "high"}
	history := []ChatMessage{{Role: "user", Content: "test"}}
	tools := []map[string]any{toolDef("studio_probe", "test", map[string]any{"value": str}, "value")}
	out, _, e := completeWithTools(context.Background(), m, "fake-ds", history, tools, func(string) {})
	if e != nil || len(out.ToolCalls) != 1 || out.Reasoning != "reason-a" {
		t.Fatal(out, e)
	}
	history = append(history, out, ChatMessage{Role: "tool", ToolCallID: "ds_call", Content: "studio-ok"})
	out, _, e = completeWithTools(context.Background(), m, "fake-ds", history, tools, func(string) {})
	if e != nil || out.Content != "OK" || n != 2 {
		t.Fatal(out, e, n)
	}
}
func TestAnthropicProviderNativeStreamAndMedia(t *testing.T) {
	n := 0
	fakeOfficialProvider(t, "api.anthropic.com", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "fake-claude" || r.Header.Get("anthropic-version") != "2023-06-01" || r.Header.Get("Authorization") != "" {
			t.Error("wrong Claude auth")
		}
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"claude-test"}],"has_more":true}`)
			return
		}
		if r.URL.Path != "/v1/messages" {
			t.Error(r.URL.Path)
		}
		n++
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		b, _ := json.Marshal(req)
		s := string(b)
		if req["max_tokens"] != float64(4096) || req["system"] != "rules" || !strings.Contains(s, "input_schema") || !strings.Contains(s, `"media_type":"image/png"`) || !strings.Contains(s, `"media_type":"application/pdf"`) {
			t.Error("wrong Claude request", s[:min(len(s), 1000)])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(x string) { fmt.Fprintf(w, "data: %s\n\n", x) }
		emit(`{"type":"message_start","message":{"usage":{"input_tokens":12},"content":[]}}`)
		if n == 1 {
			emit(`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`)
			emit(`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"checking"}}`)
			emit(`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-test"}}`)
			emit(`{"type":"content_block_stop","index":0}`)
			emit(`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_test","name":"studio_probe","input":{}}}`)
			emit(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"value\":"}}`)
			emit(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"studio-ok\"}"}}`)
			emit(`{"type":"content_block_stop","index":1}`)
			emit(`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`)
		} else {
			if !strings.Contains(s, `"signature":"sig-test"`) || !strings.Contains(s, `"tool_use_id":"toolu_test"`) || !strings.Contains(s, `"type":"tool_result"`) {
				t.Error("lost Claude continuation state")
			}
			emit(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
			emit(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"OK"}}`)
			emit(`{"type":"content_block_stop","index":0}`)
			emit(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`)
		}
		emit(`{"type":"message_stop"}`)
	})
	m := Model{Provider: "anthropic", BaseURL: "https://api.anthropic.com/v1", Model: "claude-test", Protocol: protocolMessages, MaxOutput: 4096, Context: 65536, Stream: true, PDF: true}
	im, _, e := visionProbeImage()
	if e != nil {
		t.Fatal(e)
	}
	p, e := pdfFromBytes("test.pdf", []byte("%PDF-1.4\n%%EOF"))
	if e != nil {
		t.Fatal(e)
	}
	history := []ChatMessage{{Role: "system", Content: "rules"}, {Role: "user", Content: "test", Images: []ImageSnapshot{im}, PDFs: []PDFSnapshot{p}}}
	tools := []map[string]any{toolDef("studio_probe", "test", map[string]any{"value": str}, "value")}
	out, u, e := completeWithTools(context.Background(), m, "fake-claude", history, tools, func(string) {})
	if e != nil || len(out.ToolCalls) != 1 || out.Reasoning != "checking" || u.Prompt != 12 {
		t.Fatal(out, u, e)
	}
	history = append(history, out, ChatMessage{Role: "tool", ToolCallID: "toolu_test", Content: "studio-ok"})
	out, _, e = completeWithTools(context.Background(), m, "fake-claude", history, tools, func(string) {})
	if e != nil || out.Content != "OK" || n != 2 {
		t.Fatal(out, e, n)
	}
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	var result map[string]any
	json.Unmarshal(request(t, c, "POST", "/api/config/models/discover", map[string]any{"provider": "anthropic", "baseURL": m.BaseURL, "protocol": protocolMessages, "apiKey": "fake-claude"}, 200), &result)
	if result["partial"] != true {
		t.Fatal(result)
	}
}
func TestAnthropicIncompleteToolRejected(t *testing.T) {
	var v anthropicResult
	json.Unmarshal([]byte(`{"stop_reason":"max_tokens","content":[{"type":"tool_use","id":"test","name":"write_file","input":{"path":"x"}}]}`), &v)
	if _, _, e := parseAnthropic(v); e == nil {
		t.Fatal("truncated tool accepted")
	}
}

func TestGeminiCompatibleSignatureRoundTrip(t *testing.T) {
	n := 0
	fakeOfficialProvider(t, "generativelanguage.googleapis.com", func(w http.ResponseWriter, r *http.Request) {
		n++
		if r.URL.Path != "/v1beta/openai/chat/completions" || r.Header.Get("Authorization") != "Bearer fake-google" {
			t.Error("wrong Gemini auth/path")
		}
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		b, _ := json.Marshal(req)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"id":"gemini_call","type":"function","function":{"name":"studio_probe","arguments":"{}"},"extra_content":{"google":{"thought_signature":"sig-opaque"}}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		} else {
			if !strings.Contains(string(b), `"thought_signature":"sig-opaque"`) {
				t.Error("lost Gemini signature")
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"OK"},"finish_reason":"stop"}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	m := Model{Provider: "gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", Model: "gemini-test", Protocol: protocolChat, Stream: true}
	h := []ChatMessage{{Role: "user", Content: "test"}}
	out, _, e := completeWithTools(context.Background(), m, "fake-google", h, []map[string]any{toolDef("studio_probe", "test", map[string]any{})}, func(string) {})
	if e != nil || len(out.ToolCalls) != 1 || out.ToolCalls[0].ExtraContent == nil {
		t.Fatal(out, e)
	}
	h = append(h, out, ChatMessage{Role: "tool", ToolCallID: "gemini_call", Content: "ok"})
	out, _, e = completeWithTools(context.Background(), m, "fake-google", h, nil, func(string) {})
	if e != nil || out.Content != "OK" {
		t.Fatal(out, e)
	}
	m.Model = "different"
	if providerHistory(m, h)[1].ToolCalls[0].ExtraContent != nil || h[1].ToolCalls[0].ExtraContent == nil {
		t.Fatal("signature cross-model isolation or mutation")
	}
}

func TestProviderToolProbeAndCatalogDiscovery(t *testing.T) {
	n := 0
	fakeOfficialProvider(t, "api.openai.com", func(w http.ResponseWriter, r *http.Request) {
		n++
		if r.Header.Get("Authorization") != "Bearer probe-key" {
			t.Error("auth")
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"gpt-4.1"},{"id":"account-custom"}]}`)
			return
		}
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		b, _ := json.Marshal(req)
		if !strings.Contains(string(b), "studio_probe") || req["include"] != nil || req["max_output_tokens"] != float64(4096) || req["instructions"] != nil {
			t.Error(string(b))
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"function_call","call_id":"probe1","name":"studio_probe","arguments":"{\"value\":\"studio-ok\"}","status":"completed"}]}`)
	})
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	cfg := map[string]any{"provider": "openai", "baseURL": "https://api.openai.com/v1", "protocol": protocolResponses, "apiKey": "probe-key", "context": 65536, "maxOutput": 4096}
	var out map[string]any
	json.Unmarshal(request(t, c, "POST", "/api/config/models/discover", cfg, 200), &out)
	metadata, ok := out["metadata"].(map[string]any)
	if !ok || len(metadata) != 1 || metadata["gpt-4.1"] == nil || len(out["models"].([]any)) != 2 {
		t.Fatal(out)
	}
	cfg["model"] = "gpt-4.1"
	cfg["testTools"] = true
	json.Unmarshal(request(t, c, "POST", "/api/config/models/test", cfg, 200), &out)
	if out["toolTest"] != true || len(c.models) != 0 || n != 2 {
		t.Fatal(out)
	}
}
func TestOpenAIChatOutputField(t *testing.T) {
	data := map[string]any{}
	m := Model{Provider: "openai", Protocol: protocolChat, MaxOutput: 2048, Stream: true}
	applyProviderOptions(m, data)
	if data["max_completion_tokens"] != 2048 || data["max_tokens"] != nil || data["stream_options"] == nil {
		t.Fatal(data)
	}
}
