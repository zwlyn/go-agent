package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"opencode-studio/internal/storage"
	"opencode-studio/internal/toolengine"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Only trees created by Studio are removable through this tool. A real Git
// worktree remains on disk after a crash and is never automatically removed.
type managedTree struct {
	Directory  string `json:"directory"`
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
}

var worktreeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$`)

func gitText(ctx context.Context, root string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	hideProcess(cmd)
	cmd.WaitDelay = 2 * time.Second
	b, e := cmd.CombinedOutput()
	if e != nil {
		return "", fmt.Errorf("git: %w: %s", e, clipTool(string(b), 4096))
	}
	if len(b) > 1<<20 {
		return "", errors.New("git output too large")
	}
	return strings.TrimSpace(string(b)), nil
}
func repoCommon(ctx context.Context, root string) (string, error) {
	p, e := gitText(ctx, root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if e != nil {
		return "", e
	}
	return checkedDirectory(p)
}
func (c *Core) trees() ([]managedTree, error) {
	b, e := os.ReadFile(filepath.Join(c.root, "worktrees.json"))
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	var v []managedTree
	e = json.Unmarshal(b, &v)
	return v, e
}
func (c *Core) saveTrees(v []managedTree) error {
	return storage.WriteJSON(filepath.Join(c.root, "worktrees.json"), v)
}
func worktreeEntries() []studioEntry {

	return []studioEntry{
		bindTool(toolDef("opencode_worktree_list", "List Git worktrees for the current project, including unmanaged trees. Requires Git.", map[string]any{}), toolengine.Policy{ReadOnly: true, MinWindow: 16384}, handleWorktree),
		bindTool(toolDef("opencode_worktree_create", "Create a Studio-managed Git worktree with a new branch based on HEAD. Requires Git and follows the current permission mode. Returns its absolute directory.", map[string]any{"name": str}, "name"), toolengine.Policy{MinWindow: 16384}, handleWorktree),
		bindTool(toolDef("opencode_worktree_remove", "Remove a Studio-managed Git worktree not in use. Uncommitted changes are protected unless force=true is authorized by the current permission mode.", map[string]any{"directory": str, "force": boolSchema}, "directory"), toolengine.Policy{MinWindow: 16384}, handleWorktree),
		bindTool(toolDef("opencode_session_move", "Request moving the current session to an existing workspace subdirectory or registered project or managed worktree. Follows current permission mode; takes effect after the current tool batch and resets permissions to ask. Do not perform destination-dependent calls in this batch.", map[string]any{"directory": str}, "directory"), toolengine.Policy{MinWindow: 16384}, handleWorktree),
	}
}
func (c *Core) executeWorktree(ctx context.Context, id, root string, t ToolCall) (string, *Diff) {
	fail := func(e error) (string, *Diff) { return "ERROR: " + e.Error(), nil }
	var a struct {
		Name, Directory string
		Force           bool
	}
	if e := json.Unmarshal([]byte(t.Function.Arguments), &a); e != nil {
		return fail(e)
	}
	if t.Function.Name == "opencode_session_move" {
		return c.requestSessionMove(ctx, id, root, a.Directory)
	}
	repo, e := repoCommon(ctx, root)
	if e != nil {
		return fail(e)
	}
	if t.Function.Name == "opencode_worktree_list" {
		v, e := gitText(ctx, root, "worktree", "list", "--porcelain")
		if e != nil {
			return fail(e)
		}
		return v, nil
	}
	if t.Function.Name == "opencode_worktree_create" {
		if !worktreeName.MatchString(a.Name) {
			return fail(errors.New("name must be 1–48 letters, digits, underscore or hyphen"))
		}
		tag := uid()[:12]
		dest := filepath.Join(c.root, "worktrees", a.Name+"-"+tag)
		branch := "studio/" + a.Name + "-" + tag
		if !c.approve(ctx, id, t.Function.Name, []string{dest}, "Git worktree add from "+root+"\nNew branch: "+branch+"\nGit checkout may execute configured filters/hooks.") {
			return "用户拒绝或任务取消", nil
		}
		c.fileMu.Lock()
		defer c.fileMu.Unlock()
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		current, e := repoCommon(ctx, root)
		if e != nil || current != repo {
			return fail(errors.New("repository changed"))
		}
		if e = os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
			return fail(e)
		}
		parent, e := checkedDirectory(filepath.Dir(dest))
		if e != nil || parent != filepath.Dir(dest) {
			return fail(errors.New("managed worktree parent changed"))
		}
		trees, e := c.trees()
		if e != nil {
			return fail(e)
		}
		if len(trees) >= 100 {
			return fail(errors.New("managed worktree limit reached"))
		}
		if _, e = gitText(ctx, root, "worktree", "add", "-b", branch, dest, "HEAD"); e != nil {
			return fail(e)
		}
		if e = c.saveTrees(append(trees, managedTree{dest, repo, branch})); e != nil {
			return fail(fmt.Errorf("worktree created at %s, but registry save failed: %w; inspect manually", dest, e))
		}
		return "Created worktree: " + dest + "\nBranch: " + branch, nil
	}
	if t.Function.Name != "opencode_worktree_remove" {
		return fail(errors.New("unknown worktree operation"))
	}
	dest, e := checkedDirectory(a.Directory)
	if e != nil {
		return fail(e)
	}
	if !contained(filepath.Join(c.root, "worktrees"), dest) {
		return fail(errors.New("only Studio-managed worktrees may be removed"))
	}
	if !c.approve(ctx, id, t.Function.Name, []string{dest}, fmt.Sprintf("Git worktree remove (force=%t). Force discards uncommitted files. Branch is retained.", a.Force)) {
		return "用户拒绝或任务取消", nil
	}
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	trees, e := c.trees()
	if e != nil {
		return fail(e)
	}
	idx := -1
	for i, x := range trees {
		if projectKey(x.Directory) == projectKey(dest) && x.Repository == repo {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fail(errors.New("not a managed worktree of this repository"))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.sessions {
		if contained(dest, s.Location.Directory) || (s.PendingDirectory != "" && contained(dest, s.PendingDirectory)) {
			return fail(errors.New("worktree is referenced by a session; move the session first"))
		}
	}
	args := []string{"worktree", "remove"}
	if a.Force {
		args = append(args, "--force")
	}
	args = append(args, "--", dest)
	if _, e = gitText(ctx, root, args...); e != nil {
		return fail(e)
	}
	if e = c.saveTrees(append(trees[:idx], trees[idx+1:]...)); e != nil {
		return fail(fmt.Errorf("removed tree, registry update failed: %w", e))
	}
	return "Removed worktree: " + dest, nil
}
func (c *Core) requestSessionMove(ctx context.Context, id, root, raw string) (string, *Diff) {
	fail := func(e error) (string, *Diff) { return "ERROR: " + e.Error(), nil }
	if !filepath.IsAbs(raw) {
		var e error
		raw, e = safeProjectPath(root, raw, false)
		if e != nil {
			return fail(e)
		}
	}
	dest, e := checkedDirectory(raw)
	if e != nil {
		return fail(e)
	}
	if !c.approve(ctx, id, "opencode_session_move", []string{dest}, "Move current session from "+root+" to "+dest+" after current tool batch. Prior chat history remains; permissions reset to ask.") {
		return "用户拒绝或任务取消", nil
	}
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	trees, e := c.trees()
	if e != nil {
		return fail(e)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sessions[id]
	if s == nil || ctx.Err() != nil || len(s.Queue) > 0 || (c.jobBusy(id) || c.terminalBusy(id)) || s.PendingDirectory != "" {
		return fail(errors.New("session unavailable, queued prompts or another move pending"))
	}
	allowed := contained(root, dest)
	if p, ok := c.projects[projectKey(dest)]; ok && !p.Hidden {
		allowed = true
	}
	for _, x := range trees {
		if projectKey(x.Directory) == projectKey(dest) {
			allowed = true
		}
	}
	if !allowed {
		return fail(errors.New("destination must be a project directory or managed worktree"))
	}
	s.PendingDirectory = dest
	if e = c.save(s); e != nil {
		s.PendingDirectory = ""
		return fail(e)
	}
	return "Session move scheduled for the next safe boundary: " + dest + ". Remaining calls in this batch still use the old directory.", nil
}

// Caller holds c.mu. Never auto-replay moves after a process restart.
func (c *Core) applyPendingMove(s *Session) error {
	if s.PendingDirectory == "" {
		return nil
	}
	dest, e := checkedDirectory(s.PendingDirectory)
	if e != nil {
		return e
	}
	old := *s
	oldProjects := make(map[string]Project, len(c.projects))
	for k, v := range c.projects {
		oldProjects[k] = v
	}
	s.PendingDirectory = ""
	s.Location.Directory = dest
	if s.Task != nil {
		s.Task = s.Task.Clone()
		s.Task.Epoch++
	}
	s.Changes = nil
	s.Budget = ContextBudget{}
	s.Checkpoint = nil
	s.Tokens = 0
	s.PermissionMode = modeAsk
	c.ensureProject(dest, true)
	if e = c.saveProjects(); e != nil {
		*s = old
		c.projects = oldProjects
		return e
	}
	if e = c.save(s); e != nil {
		*s = old
		c.projects = oldProjects
		_ = c.saveProjects()
		return e
	}
	c.emit("session.updated", map[string]string{"sessionID": s.ID})
	return nil
}
