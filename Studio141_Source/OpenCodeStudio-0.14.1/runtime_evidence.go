package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

// Read-only search errors are often expected during exploration. Failed
// side-effecting operations and commands, in contrast, must not be hidden by
// a later text-only success claim. Command recovery is scoped to the actual
// invocation and working directory; other tools retain legacy recovery policy.
func runtimeCritical(name string) bool {
	if name == "todowrite" || name == "job_cancel" {
		return false
	}
	p, ok := studioRegistry().Policy(name)
	return !ok || !p.ReadOnly
}

// Only jobs actually launched by this turn (typed executor IDs, not text parsed
// from model replies) can block it. A completed but unread job is not evidence.
func (c *Core) runtimeJobBlockers(owner string, tracked map[string]bool) string {
	ids := make([]string, 0, len(tracked))
	for id := range tracked {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var blockers []string
	for _, id := range ids {
		j, _, ok := c.jobs.Get(owner, id)
		if !ok {
			blockers = append(blockers, id+": unknown")
			continue
		}
		if j.Status != "finished" {
			blockers = append(blockers, fmt.Sprintf("%s: %s", id, j.Status))
			continue
		}
		if !tracked[id] {
			blockers = append(blockers, id+": finished but result not retrieved")
		}
	}
	if len(blockers) == 0 {
		return ""
	}
	return "background job results unresolved (use job_status with wait_ms if running): " + strings.Join(blockers, ", ")
}

// Use full call arguments rather than capped display evidence. Timeout is not
// part of identity: a retry may legitimately allow more time.
func commandRecoveryIdentity(name, executable string, args []string, dir string) string {
	if len(args) == 0 {
		args = nil
	}
	raw, _ := json.Marshal(struct {
		Name, Executable, Dir string
		Args                  []string
	}{name, filepath.Clean(executable), filepath.Clean(dir), args})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// Only a successful fresh execution of exactly the same Go package test suite
// may also resolve a cached-form failure. No aliases for shell, extra flags,
// other test selectors, executables or directories; never accept the reverse.
func freshGoTestAliases(executable string, args []string, dir string) []string {
	goPath, err := exec.LookPath("go")
	if err != nil || !filepath.IsAbs(goPath) || filepath.Clean(goPath) != filepath.Clean(executable) {
		return nil
	}
	if !reflect.DeepEqual(args, []string{"test", "-count=1", "./..."}) {
		return nil
	}
	return []string{"run_command:" + commandRecoveryIdentity("run_command", executable, []string{"test", "./..."}, dir)}
}
func runtimeRecoveryScope(t ToolCall, root string, ev ToolEvidence) (scope, label string, resolve bool) {
	name := t.Function.Name
	switch name {
	case "write_file", "edit_file", "edit_ranges":
		var a struct{ Path string }
		if json.Unmarshal([]byte(t.Function.Arguments), &a) != nil || a.Path == "" {
			return name + ":preflight", name + " pre-execution rejection", false
		}
		p, _, e := plannedWritePath(root, a.Path)
		if e != nil {
			return name + ":preflight", name + " pre-execution rejection", false
		}
		raw, _ := json.Marshal([]string{name, filepath.Clean(p)})
		key := fmt.Sprintf("%x", sha256.Sum256(raw))
		return name + ":" + key, name + " target " + capEvidence(a.Path, 160), ev.Status == "finished"
	case "run_command", "shell":
		if ev.recoveryKey != "" {
			key := ev.recoveryKey
			return name + ":" + key, name + " invocation " + key[:10] + " (call " + capEvidence(ev.CallID, 80) + ")", ev.ExitCode != nil && *ev.ExitCode == 0
		}
		// Rejected parameters, missing program/workdir, etc. before any launch
		// may be corrected by a different invocation. Actual execution failures
		// (including a launch attempt with a capture) are scoped exactly.
		if ev.Status == "failed" && ev.ExitCode == nil && ev.LogID == "" && ev.JobID == "" {
			return name + ":preflight", name + " pre-execution rejection", false
		}
		var a struct {
			Program, Command, Workdir string
			Args                      []string
			Background                bool
		}
		if json.Unmarshal([]byte(t.Function.Arguments), &a) != nil {
			return name, name, false
		}
		dir := filepath.Clean(filepath.Join(root, a.Workdir))
		if a.Workdir != "" {
			if p, e := safeProjectPath(root, a.Workdir, false); e == nil {
				dir = p
			}
		}
		if len(a.Args) == 0 {
			a.Args = nil
		}
		raw, _ := json.Marshal(struct {
			Name, Dir, Program, Command string
			Args                        []string
			Background                  bool
		}{name, dir, a.Program, a.Command, a.Args, a.Background})
		key := fmt.Sprintf("%x", sha256.Sum256(raw))
		return name + ":" + key, name + " invocation " + key[:10] + " (call " + capEvidence(ev.CallID, 80) + ")", !a.Background && ev.ExitCode != nil && *ev.ExitCode == 0
	default:
		return name, name, true
	}
}
