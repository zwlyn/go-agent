package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"opencode-studio/internal/runcontrol"
	"opencode-studio/internal/taskstate"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Binding is configuration identity, not permission or a filesystem snapshot.
func resumeBinding(s *Session, m Model) string {
	root, e := filepath.EvalSymlinks(s.Location.Directory)
	if e != nil {
		return ""
	}
	st, e := os.Stat(root)
	if e != nil || !st.IsDir() {
		return ""
	}
	if s.Task == nil || s.Task.Anchor < 1 || s.Task.Anchor > len(s.History) {
		return ""
	}
	b, _ := json.Marshal(struct {
		Root     string
		Model    Model
		Policy   RuntimePolicy
		TaskID   string
		Anchor   int
		Original ChatMessage
	}{root, m, runtimePolicy(s), s.Task.ID, s.Task.Anchor, s.History[s.Task.Anchor-1]})
	d := sha256.Sum256(b)
	return hex.EncodeToString(d[:])
}

// Only operations whose outcomes we can reason about in this first version.
// In particular, do not infer that a finished shell command has no continuing
// effects, or that an unsuccessful mutation had no effects.
func resumeKnownTool(name string) bool {
	switch name {
	case "read_file", "list_files", "glob_files", "grep_text", "repo_map", "read_session_history", "load_skill", "todowrite", discoveryTool, "write_file", "edit_file", "edit_ranges":
		return true
	}
	return false
}
func resumeMutation(name string) bool {
	switch name {
	case "write_file", "edit_file", "edit_ranges":
		return true
	}
	return false
}
func resumeSignature(t ToolCall) string {
	var args map[string]any
	d := json.NewDecoder(strings.NewReader(t.Function.Arguments))
	d.UseNumber()
	if d.Decode(&args) != nil || args == nil {
		return ""
	}
	if p, ok := args["path"].(string); ok {
		path := filepath.ToSlash(filepath.Clean(p))
		if runtime.GOOS == "windows" {
			path = strings.ToLower(path)
		}
		args["path"] = path
	}
	b, _ := json.Marshal(args)
	return t.Function.Name + "\x00" + string(b)
}

// Validate every call/reply against its durable record. No old history is
// replayed. If the ledger was truncated or the outcome is ambiguous, refuse.
func (c *Core) resumeCandidate(s *Session, m Model) (map[string]bool, error) {
	if c.closed || c.active[s.ID] != nil || s.Time.Archived != 0 || s.LastState != "interrupted" || len(s.Queue) > 0 {
		return nil, errors.New("仅可续接未归档、无队列的已中断任务")
	}
	task := s.Task
	if task == nil || task.ResumeBinding == "" || task.ResumeBinding != resumeBinding(s, m) || task.ResumeCount >= 3 {
		return nil, errors.New("检查点缺失、配置已变化或已达续接上限")
	}
	policy := runPolicy(s)
	if policy.Mode != "normal" && policy.Mode != "goal" {
		return nil, errors.New("当前仅支持普通/目标模式的安全续接")
	}
	if isGoalMode(policy.Mode) && (effectiveMode(s) == modeRead || effectiveMode(s) == modePlan) {
		return nil, errors.New("目标模式需要相应的当前权限")
	}
	if task.Anchor < 1 || task.Anchor > len(s.History) || s.History[task.Anchor-1].Role != "user" || len(task.Steering) > 0 || task.Plan != nil || task.OmittedRecords != 0 || task.Rounds >= policy.MaxRounds {
		return nil, errors.New("任务边界、计划或剩余轮次不支持续接")
	}
	if _, e := restoreTaskContract(s.Location.Directory, s.History[task.Anchor-1].Content, task.Contract); e != nil {
		return nil, fmt.Errorf("验收基线不可续接: %w", e)
	}
	if c.jobs != nil && c.jobs.CountActive(s.ID) > 0 {
		return nil, errors.New("存在活动后台任务")
	}
	if !safeCheckpointBoundary(s.History, len(s.History)) {
		return nil, errors.New("原始工具协议历史不完整")
	}
	records := map[int]bool{}
	prior := map[string]bool{}
	calls := map[int]ToolCall{}
	latestWrites := map[string]taskstate.Record{}
	for i := task.Anchor; i < len(s.History); i++ {
		h := s.History[i]
		if h.Role == "user" {
			return nil, errors.New("存在新的用户轮次，原任务边界已改变")
		}
		if h.Role != "assistant" {
			continue
		}
		for j, t := range h.ToolCalls {
			calls[i+2+j] = t
		}
	}
	for _, r := range task.Records {
		t, ok := calls[r.Index]
		if !ok || records[r.Index] || r.ID == "" || t.ID != r.CallID || t.Function.Name != r.Tool || s.History[r.Index-1].ToolCallID != r.CallID {
			return nil, errors.New("检查点证据与历史不一致")
		}
		records[r.Index] = true
		if r.JobID != "" {
			return nil, errors.New("有后台任务证据，需人工核查")
		}
		switch r.Status {
		case "not_started", "skipped":
			continue
		case "finished":
			if !resumeKnownTool(r.Tool) {
				return nil, fmt.Errorf("操作 %s 不在安全恢复范围内", r.Tool)
			}
			if resumeMutation(r.Tool) {
				sig := resumeSignature(t)
				if sig == "" {
					return nil, errors.New("已执行操作参数不可校验")
				}
				if task.JournalVersion != 1 || r.ResultPath == "" || r.ResultSHA256 == "" {
					return nil, errors.New("已完成写入缺少可信结果指纹，需人工核查")
				}
				var a struct{ Path string }
				if json.Unmarshal([]byte(t.Function.Arguments), &a) != nil || filepath.Clean(a.Path) != filepath.Clean(r.ResultPath) {
					return nil, errors.New("写入证据路径不一致")
				}
				path := filepath.ToSlash(filepath.Clean(r.ResultPath))
				key := path
				if runtime.GOOS == "windows" {
					key = strings.ToLower(key)
				}
				if prev, ok := latestWrites[key]; !ok || r.Index > prev.Index {
					latestWrites[key] = r
				}
				prior[sig] = true
			}
		case "failed", "denied":
			if !resumeKnownTool(r.Tool) || resumeMutation(r.Tool) {
				return nil, errors.New("有未确认副作用的失败操作，需人工核查")
			}
		default:
			return nil, errors.New("存在结果未知或未完成的操作，禁止自动续接")
		}
	}
	root, err := filepath.EvalSymlinks(s.Location.Directory)
	if err != nil {
		return nil, err
	}
	for _, r := range latestWrites {
		text, e := contractRead(root, filepath.ToSlash(filepath.Clean(r.ResultPath)))
		if e != nil || textDigest(text) != r.ResultSHA256 {
			return nil, errors.New("已完成文件发生变化或无法核验，禁止续接")
		}
	}
	if len(records) != len(calls) {
		return nil, errors.New("检查点缺少工具记录")
	}
	if task.Progress.Required != isGoalMode(policy.Mode) {
		return nil, errors.New("完成门槛与原任务不一致")
	}
	return prior, nil
}
func (c *Core) startResume(s *Session) error {
	m, ok := c.models[s.Model.ID]
	if !ok {
		return errors.New("原模型不可用")
	}
	prior, e := c.resumeCandidate(s, m)
	if e != nil {
		return e
	}
	contract, e := restoreTaskContract(s.Location.Directory, s.History[s.Task.Anchor-1].Content, s.Task.Contract)
	if e != nil {
		return e
	}
	key, _, e := c.modelKey(m, "", false)
	if e != nil {
		return e
	}
	old := s.Task
	oldState := s.LastState
	s.Task = s.Task.Clone()
	s.Task.ResumeCount++
	s.Task.Epoch++
	s.LastState = "running"
	if e = c.save(s); e != nil {
		s.Task = old
		s.LastState = oldState
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(runPolicy(s).TaskMinutes)*time.Minute)
	c.active[s.ID] = cancel
	c.emit("session.execution.started", map[string]string{"sessionID": s.ID})
	c.wg.Add(1)
	go c.run(ctx, s.ID, m, key, &resumeRun{Prior: prior, Progress: s.Task.Progress, Rounds: s.Task.Rounds, Contract: contract})
	return nil
}

type resumeRun struct {
	Contract *taskContract
	Prior    map[string]bool
	Progress runcontrol.ExecutionSnapshot
	Rounds   int
}

const resumeInstruction = "\nExplicit user-authorized continuation of the original interrupted task. The host has not replayed any tools. Completed tool records are historical observations, not fresh validation: inspect current files as needed. Preserve the checklist, do not repeat completed mutations or assume they are still valid; start only new necessary work. Current permissions apply."

func (r *resumeRun) duplicate(calls []ToolCall) bool {
	if r == nil {
		return false
	}
	for _, t := range calls {
		if resumeMutation(t.Function.Name) && r.Prior[resumeSignature(t)] {
			return true
		}
	}
	return false
}
func resumeErrorText() string {
	return strings.TrimSpace("The host rejected the entire proposed batch before execution: it repeats a completed mutation from the interrupted run. Inspect the current file and choose a different necessary action or finish with actual verification. No tool ran.")
}
