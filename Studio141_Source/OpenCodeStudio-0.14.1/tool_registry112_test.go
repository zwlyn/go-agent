package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"opencode-studio/internal/toolengine"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Generated against the unmodified 0.11.1 source archive. Includes ordered
// definitions and complete schemas, not just tool counts or names.
func TestToolCatalogCompatibility112(t *testing.T) {
	b, e := os.ReadFile("tests/fixtures/tool-catalog-0.11.1-sha256.json")
	if e != nil {
		t.Fatal(e)
	}
	var want map[string]string
	if e = json.Unmarshal(b, &want); e != nil {
		t.Fatal(e)
	}
	got := map[string]string{}
	put := func(k string, defs []map[string]any) {
		// v0.11.6 intentionally corrected approval-related descriptions only.
		for _, d := range defs {
			f := d["function"].(map[string]any)
			text, _ := f["description"].(string)
			text = strings.ReplaceAll(text, "Follows current permission mode; never send private project data.", "Approval required; never send private project data.")
			text = strings.ReplaceAll(text, "Each URL including redirects is checked against the current permission mode.", "Approval required per URL including redirects.")
			if toolengine.Name(d) == "get_weather" {
				text = strings.ReplaceAll(text, "Follows current permission mode.", "Approval required.")
			}
			text = strings.ReplaceAll(text, "subject to the current permission mode.", "with explicit approval.")
			text = strings.ReplaceAll(text, "subject to the current permission mode;", "after approval;")
			text = strings.ReplaceAll(text, "Requires Git and follows the current permission mode.", "Requires approval and Git.")
			text = strings.ReplaceAll(text, "unless force=true is authorized by the current permission mode.", "unless force is explicitly approved.")
			text = strings.ReplaceAll(text, "Follows current permission mode; takes effect after the current tool batch and resets permissions to ask.", "Requires approval; takes effect after the current tool batch.")
			text = strings.ReplaceAll(text, "Ask the user one or more structured questions for genuinely missing information or decisions; do not use for routine tool approval. Pauses until answered or dismissed.", "Ask the user one or more structured questions; pauses until answered or dismissed.")
			// 0.13.6 intentionally extends only the existing subagent schema.
			// Normalize these two new optional arguments for the historical hash;
			// Test136GroupSchema checks their live presence and validation separately.
			if toolengine.Name(d) == "subagent" {
				text = strings.ReplaceAll(text, "Default background=true returns a job ID for a single investigation; set background=false to await the actual result.", "Default background=true returns a job ID; set background=false to await the actual result.")
				text = strings.ReplaceAll(text, "For 2–3 independent read-only questions, supply investigations (specific questions); prompt is shared task context. Group defaults to foreground and serial; parallelism=2 only when model capacity allows. Group returns bounded branch findings and deduplicated read evidence, not proof of task completion. Do not delegate simple tasks.", "Parallel work only on independent questions.")
				props := f["parameters"].(map[string]any)["properties"].(map[string]any)
				delete(props, "investigations")
				delete(props, "parallelism")
			}
			// 0.14.1 documents existing validation only. The historical schema
			// and tool selection stay frozen; TestTodo141ContractMatchesValidation
			// verifies the live description and actual validator independently.
			if toolengine.Name(d) == "todowrite" {
				text = strings.ReplaceAll(text, "Use for multi-step tasks; at most 24 items and at most one in_progress item at a time. Each content must be nonempty and at most 320 bytes. Mark completed only after verifying actual work.", "Use for multi-step tasks; mark completed only after verifying actual work.")
			}
			f["description"] = text
		}
		b, e := json.Marshal(defs)
		if e != nil {
			t.Fatal(e)
		}
		got[k] = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	put("definitions", definitions())
	for _, m := range []string{modeAsk, modeRead, modePlan, modeEdit, modeFull} {
		put(m+"/base", toolsForMode(m))
		for _, table := range []bool{false, true} {
			put(fmt.Sprintf("%s/session/%t", m, table), toolsForSession(m, table))
			for _, window := range []int{0, 4096, 8191, 8192, 16383, 16384, 32767, 32768, 65536} {
				for _, net := range []bool{false, true} {
					put(fmt.Sprintf("%s/%t/%d/%t", m, table, window, net), runtimeTools(m, table, window, net))
				}
			}
		}
	}
	if len(want) != 196 {
		t.Fatalf("unexpected baseline scenarios: %d", len(want))
	}
	if len(got) != len(want) {
		t.Fatalf("catalog scenario count %d vs %d", len(got), len(want))
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("changed schema/selection/order: %s", k)
		}
	}
}
func TestToolRegistryChildAndOptionalTools112(t *testing.T) {
	defs := studioRegistry().Definitions(toolengine.Selection{Child: true, Mode: modeFull, Tables: true, Network: true, History: true, Browser: true, Window: 65536})
	names := []string{}
	for _, d := range defs {
		names = append(names, toolengine.Name(d))
	}
	if !reflect.DeepEqual(names, []string{"glob_files", "grep_text", "list_files", "read_file"}) {
		t.Fatal(names)
	}
	for _, m := range []string{modeAsk, modeRead, modePlan, modeEdit, modeFull} {
		for _, w := range []int{8192, 12287, 12288, 16384, 32768} {
			defs = studioRegistry().Definitions(toolengine.Selection{Mode: m, Window: w, Network: true, History: true, Browser: true, ExtrasOnly: true})
			names = nil
			for _, d := range defs {
				names = append(names, toolengine.Name(d))
			}
			var want []string
			if w >= 12288 {
				want = append(want, "read_session_history")
			}
			if w >= 16384 && m != modeRead && m != modePlan {
				want = append(want, "browser")
			}
			if !reflect.DeepEqual(names, want) {
				t.Fatalf("%s %d: %v != %v", m, w, names, want)
			}
		}
	}
}
func TestToolAdapterTypedReadAndIndependentScope112(t *testing.T) {
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "用户拒绝示例.txt"), []byte("text"), 0600); e != nil {
		t.Fatal(e)
	}
	scope, mode := (&Core{}).toolScope("child", root, nil, true)
	if mode != modeRead || scope.ports != (toolPorts{}) {
		t.Fatal("child inherited parent service ports")
	}
	defs := studioRegistry().Definitions(toolengine.Selection{Child: true})
	snap, e := toolengine.NewSnapshot(defs)
	if e != nil {
		t.Fatal(e)
	}
	// No Core, HTTP server, model, session, or permission service required for this
	// pure read-only adapter; child scope explicitly forbids native-media forwarding.
	r := studioRegistry().Execute(context.Background(), toolScope{root: root, child: true}, toolengine.Call{Name: "list_files", Arguments: `{"path":"."}`}, modeRead, &snap, nil)
	if r.Status != toolengine.Finished || !strings.Contains(r.Text, "用户拒绝示例.txt") {
		t.Fatalf("literal filename incorrectly classified: %+v", r)
	}
	r = studioRegistry().Execute(context.Background(), toolScope{root: root, child: true}, toolengine.Call{Name: "read_file", Arguments: `{"path":"用户拒绝示例.txt"}`}, modeRead, &snap, nil)
	if r.Status != toolengine.Finished || !strings.Contains(r.Text, "text") {
		t.Fatal(r)
	}
}
func TestMCPDirectToolConnectionBinding112(t *testing.T) {
	// The old projection must not silently send a call to a replacement service.
	c := &Core{mcp: map[string]*mcpConn{}, sessions: map[string]*Session{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tool := MCPTool{Name: "probe", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}}
	old := &mcpConn{ctx: ctx, tools: []MCPTool{tool}}
	c.mcp["test"] = old
	defs, resolver := c.mcpProjection(modeAsk, 65536)
	snap, e := toolengine.NewSnapshot(defs)
	if e != nil {
		t.Fatal(e)
	}
	c.mcp["test"] = &mcpConn{ctx: ctx, tools: []MCPTool{tool}}
	r, _, ev := c.executeRecordedSnapshot(ctx, "x", t.TempDir(), testCall("old", mcpToolName("test", "probe"), `{}`), &snap, resolver, "ev")
	if ev.Status != "failed" || !strings.Contains(r, "connection changed") || len(c.pendingPermissions()) != 0 {
		t.Fatalf("stale connection reached approval: %s %+v", r, ev)
	}
}
