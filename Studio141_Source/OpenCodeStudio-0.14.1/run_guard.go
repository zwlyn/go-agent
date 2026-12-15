package main

import (
	"encoding/json"
	"opencode-studio/internal/runcontrol"
	"strings"
	"time"
)

func observation(t ToolCall, result, status string, hasMedia bool) (runcontrol.Observation, bool) {
	if hasMedia || status == "denied" || status == "interrupted" {
		return runcontrol.Observation{}, false
	}
	if status != "failed" {
		switch t.Function.Name {
		case "list_files", "read_file", "glob_files", "grep_text", "load_skill", "read_tool_output", "read_spreadsheet", "query_spreadsheet", "read_session_history":
		default:
			return runcontrol.Observation{}, false
		}
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(t.Function.Arguments))
	dec.UseNumber()
	args := t.Function.Arguments
	if dec.Decode(&v) == nil {
		if b, e := json.Marshal(v); e == nil {
			args = string(b)
		}
	}
	return runcontrol.Observation{Tool: t.Function.Name, Args: args, Result: result}, true
}

const loopWarning = "\nRuntime detected repeated identical read-only or failed tool results. Do not repeat the same investigation without a new reason. Change the search strategy, use the evidence already obtained, or explain what blocks progress."
const loopStop = "检测到无进展工具循环：最近10轮中5次相同的只读或失败工具及结果。已停止本次任务；历史保留，请调整策略后继续。"

func modelWaitLimits(m Model) (time.Duration, time.Duration) {
	first, idle := 300, 120
	if m.FirstWaitSeconds >= 10 && m.FirstWaitSeconds <= 1800 {
		first = m.FirstWaitSeconds
	}
	if m.IdleWaitSeconds >= 10 && m.IdleWaitSeconds <= 1800 {
		idle = m.IdleWaitSeconds
	}
	return time.Duration(first) * time.Second, time.Duration(idle) * time.Second
}

// Only typed pre-execution rejection qualifies. Unknown/possibly changing
// operations reset the window; successful local reads and checklist updates
// do not hide repeated identical invalid calls.
func recoveryObservation(t ToolCall, result string, ev ToolEvidence, selectionOnly bool) (runcontrol.Observation, bool, bool) {
	if selectionOnly {
		return runcontrol.Observation{}, false, true
	}
	if ev.preflight && ev.Status == "failed" && ev.ExitCode == nil && ev.JobID == "" && ev.LogID == "" && ev.recoveryKey == "" {
		ob, ok := observation(t, result, ev.Status, len(ev.images)+len(ev.pdfs) > 0)
		return ob, ok, !ok
	}
	if ev.Status == "finished" && t.Function.Name == "todowrite" {
		return runcontrol.Observation{}, false, false
	}
	// Only selected local text observations are treated as non-mutating.
	if ev.Status == "finished" && len(ev.images)+len(ev.pdfs) == 0 {
		switch t.Function.Name {
		case "read_file", "list_files", "glob_files", "grep_text", "load_skill", "read_session_history", "read_tool_output":
			return runcontrol.Observation{}, false, false
		}
	}
	return runcontrol.Observation{}, false, true
}

const preflightWarning = "\nRuntime recovery: repeated pre-execution rejection. No tool operation was performed for the rejected call. Inspect the actual tool error and advertised schema or executable/workdir; correct the arguments or choose a different permitted approach. Do not send the same rejected call again without a changed prerequisite."
const preflightStop = "重复的工具调用启动前拒绝：最近6轮中4次相同的参数或启动前错误，期间没有可能改变执行条件的操作。已停止任务，保留全部失败证据，请修正参数或环境后继续。"
