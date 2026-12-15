package main

import (
	"context"
	"encoding/json"
	"fmt"
	"opencode-studio/internal/toolengine"
	"strings"
)

const discoveryTool = "discover_tools"

// Selection is local to one main Agent run. It has no execution authority:
// candidates must already be filtered by the live registry/permission policy.
// A selected group remains selected for the run, preventing per-turn churn.
type adaptiveCatalog struct {
	enabled map[string]bool
	order   []string
	known   map[string]bool
}

func newAdaptiveCatalog() *adaptiveCatalog {
	return &adaptiveCatalog{enabled: map[string]bool{}, known: map[string]bool{}}
}

var deferredGroups = []string{"web", "browser", "terminal", "worktree", "mcp"}

func toolGroup(name string) string {
	switch name {
	case "websearch", "webfetch", "get_weather":
		return "web"
	case "browser":
		return "browser"
	case "terminal_exec", "write_stdin", "terminal_end":
		return "terminal"
	case "opencode_worktree_list", "opencode_worktree_create", "opencode_worktree_remove", "opencode_session_move":
		return "worktree"
	case "mcp_list", "mcp_call":
		return "mcp"
	}
	if strings.HasPrefix(name, "mcp_") {
		return "mcp"
	}
	return ""
}

func (a *adaptiveCatalog) seed(task string) {
	q := strings.ToLower(task)
	cues := []struct {
		group string
		terms []string
	}{
		{"web", []string{"http://", "https://", "websearch", "webfetch", "get_weather", "web search", "search the web", "online search", "weather", "网页", "联网", "网络搜索", "网上", "搜索互联网", "天气", "官方网站", "官网", "最新资料", "最新消息", "实时信息", "查一下", "查找资料", "上网"}},
		{"browser", []string{"browser", "webview", "playwright", "浏览器", "网页点击", "打开网页", "页面自动化", "网页截图"}},
		{"terminal", []string{"terminal_exec", "write_stdin", "conpty", "interactive terminal", "交互式终端", "交互终端", "伪终端", " pty", "pty ", "(pty)"}},
		{"worktree", []string{"worktree", "checkout-inventory", "checkout inventory", "linked checkout", "工作树", "关联检出", "切换工作区", "移动会话", "session_move"}},
		{"mcp", []string{"mcp", "model context protocol"}},
	}
	for _, c := range cues {
		for _, term := range c.terms {
			if strings.Contains(q, term) {
				a.enabled[c.group] = true
				break
			}
		}
	}
}

func discoveryDefinition() map[string]any {
	return toolDef(discoveryTool, "Expose optional tool groups for the NEXT model turn (not execution, not approval). web=public search/fetch/weather; browser=interactive pages; terminal=PTY/stdin; worktree=Git worktrees/session move; mcp=connected external tools. Select only needed groups. If no group is suitable, all restores the full eligible catalog. Do not invoke newly exposed tools in this same batch.", map[string]any{"group": map[string]any{"type": "string", "enum": []string{"web", "browser", "terminal", "worktree", "mcp", "all"}}}, "group")
}

// Return the exact advertised catalog and a per-turn discovery handler. No
// hidden tool may execute from the full list. Catalog order only changes on
// activation or eligibility changes (permissions, connections, window, etc.).
func (a *adaptiveCatalog) project(full []map[string]any, resolver dynamicToolResolver) ([]map[string]any, dynamicToolResolver, map[string]string) {
	byName := map[string]map[string]any{}
	groups := map[string][]string{}
	hidden := map[string]string{}
	// Core tools are intentionally kept visible, including history, verification,
	// logs, checklist, job control, attached tables, and read-only subagents.
	for _, d := range full {
		n := toolengine.Name(d)
		byName[n] = d
		g := toolGroup(n)
		if g != "" {
			groups[g] = append(groups[g], n)
		}
		if g == "" || a.enabled[g] {
			a.remember(n)
		} else {
			hidden[n] = g
		}
	}
	// Always keep discovery once exposed so a successful activation does not
	// remove a previously cached tool. No discovery is needed if no optional
	// group exists or all are already active on the first request.
	if len(hidden) > 0 || a.known[discoveryTool] {
		byName[discoveryTool] = discoveryDefinition()
		a.remember(discoveryTool)
	}
	out := make([]map[string]any, 0, len(byName))
	for _, n := range a.order {
		if d, ok := byName[n]; ok {
			if _, deferred := hidden[n]; !deferred {
				out = append(out, d)
			}
		}
	}
	return out, func(name string) (studioHandler, toolengine.Policy, bool) {
		if name != discoveryTool {
			if resolver == nil {
				return nil, toolengine.Policy{}, false
			}
			return resolver(name)
		}
		return func(ctx context.Context, scope toolScope, call toolengine.Call) studioResult {
			if ctx.Err() != nil {
				return legacyError(ctx.Err())
			}
			var arg struct {
				Group string `json:"group"`
			}
			if err := json.Unmarshal([]byte(call.Arguments), &arg); err != nil {
				return legacyError(err)
			}
			var names []string
			for _, g := range deferredGroups {
				if (arg.Group == g || arg.Group == "all") && len(groups[g]) > 0 && !a.enabled[g] {
					a.enabled[g] = true
					names = append(names, groups[g]...)
				}
			}
			if len(names) == 0 {
				return studioResult{Text: "ERROR: No additional eligible tools in this group (already exposed or unavailable under current settings, permissions, connections and model window). Do not repeat this discovery. No operation executed.", Status: toolengine.Failed}
			}
			return successResult(fmt.Sprintf("Eligible tools will be advertised on the next model turn: %s. This is discovery only; no operation executed. Existing permission checks still apply.", strings.Join(names, ", ")))
		}, toolengine.Policy{ReadOnly: true}, true
	}, hidden
}
func (a *adaptiveCatalog) remember(n string) {
	if !a.known[n] {
		a.order = append(a.order, n)
		a.known[n] = true
	}
}

const adaptivePrompt = "\nOptional tools may be deferred to reduce context. Use discover_tools to expose a needed group when offered (web for public search/fetch/weather, browser for interactive pages, terminal for PTY, worktree for Git worktrees, mcp for external tools). Discovery is not execution or approval. Newly exposed tools can only be used on the next model turn. If discovery is not offered, use the currently declared tools. Never assume a missing tool is permitted or available."

func adaptiveEnabled(p Preferences) bool { return p.AdaptiveTools == nil || *p.AdaptiveTools }
func cacheFriendlyEnabled(p Preferences) bool {
	return p.CacheFriendlyPrompt == nil || *p.CacheFriendlyPrompt
}
