package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestMCPMalformedHTTPResponseInvalidatesConnection114(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Method string
			ID     int
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch q.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18"}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			result = map[string]any{"tools": []any{fixtureMCPTool()}}
		default:
			calls.Add(1)
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":999,"result":{}}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": result})
	}))
	defer server.Close()
	m, e := newMCP(context.Background(), "test", MCPConfig{Type: "remote", URL: server.URL}, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer m.close()
	if _, e = m.rpc(context.Background(), "tools/call", nil, false); e == nil {
		t.Fatal("accepted bad ID")
	}
	if m.ctx.Err() == nil {
		t.Fatal("uncertain transport still connected")
	}
	if _, e = m.rpc(context.Background(), "tools/call", nil, false); e == nil || calls.Load() != 1 {
		t.Fatal(e, calls.Load())
	}
}

func TestMCPExplicitRemoteErrorKeepsConnection114(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Method string
			ID     int
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch q.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18"}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			result = map[string]any{"tools": []any{fixtureMCPTool()}}
		default:
			if calls.Add(1) == 1 {
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"error":{"code":-32602,"message":"invalid params"}}`, q.ID)
				return
			}
			result = map[string]any{"content": []any{}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": result})
	}))
	defer server.Close()
	m, e := newMCP(context.Background(), "test", MCPConfig{Type: "remote", URL: server.URL}, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer m.close()
	if _, e = m.rpc(context.Background(), "tools/call", nil, false); e == nil || m.ctx.Err() != nil {
		t.Fatal(e, "explicit RPC error disconnected transport")
	}
	if _, e = m.rpc(context.Background(), "tools/call", nil, false); e != nil || calls.Load() != 2 {
		t.Fatal(e, calls.Load())
	}
}
