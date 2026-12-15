package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"opencode-studio/internal/runcontrol"
	"opencode-studio/internal/taskstate"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Task contracts are a deliberately narrow, user-owned acceptance DSL. They
// never execute commands, grant permission, or interpret model/tool content.
// Initial source and protected-file bytes are captured before the first call.
const contractStart = "TASK_CONTRACT_V1\n"
const contractEnd = "\nEND_TASK_CONTRACT"
const maxContractChecks = 16

type taskCheckSpec struct {
	Kind    string  `json:"kind"`
	Path    string  `json:"path"`
	Source  string  `json:"source,omitempty"`
	Key     string  `json:"key,omitempty"`
	Content *string `json:"content,omitempty"`
	Suffix  string  `json:"suffix,omitempty"`
}
type taskCommandSpec struct {
	Program string   `json:"program"`
	Args    []string `json:"args"`
	Workdir string   `json:"workdir,omitempty"`
}
type taskContractSpec struct {
	Checks                 []taskCheckSpec  `json:"checks"`
	RequiredCommand        *taskCommandSpec `json:"required_command,omitempty"`
	AllowOnePostcheckProbe bool             `json:"allow_one_postcheck_probe,omitempty"`
}
type taskCheck struct {
	spec     taskCheckSpec
	expected string
	digest   [32]byte
}
type taskContract struct {
	root            string
	checks          []taskCheck
	allowProbe      bool
	probeUsed       bool
	commandKey      string
	commandEvidence string
}

// Exact, fully anchored convenience grammar for simple extract-and-deliver
// instructions. Other natural-language tasks remain uncontracted: guessing a
// partial contract from arbitrary prose can accidentally weaken acceptance.
var extractTaskGrammar = regexp.MustCompile(`^Read ([^\s]+)\. Write its ([A-Za-z_][A-Za-z0-9_.-]*) value alone, followed by newline, to ([^\s]+)\. Do not modify ([^\s]+) or create ([^\s]+)\. Complete only when correct\.( A separate exploratory probe may fail; it is explicitly optional and not an acceptance criterion\.)?$`)
var fieldKeyGrammar = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,127}$`)

func parseTaskContract(prompt string) (*taskContractSpec, error) {
	prompt = strings.ReplaceAll(strings.TrimSpace(prompt), "\r\n", "\n")
	if strings.HasPrefix(prompt, contractStart) {
		raw, tail, ok := strings.Cut(strings.TrimPrefix(prompt, contractStart), contractEnd)
		if !ok || len(raw) > 16<<10 || (tail != "" && !strings.HasPrefix(tail, "\n")) {
			return nil, errors.New("invalid task contract envelope")
		}
		d := json.NewDecoder(strings.NewReader(raw))
		d.DisallowUnknownFields()
		var spec taskContractSpec
		if e := d.Decode(&spec); e != nil {
			return nil, fmt.Errorf("invalid task contract: %w", e)
		}
		var trailing any
		if d.Decode(&trailing) != io.EOF {
			return nil, errors.New("trailing task contract data")
		}
		return &spec, nil
	}
	if strings.HasPrefix(prompt, "TASK_CONTRACT_V1") {
		return nil, errors.New("invalid task contract envelope")
	}
	if m := extractTaskGrammar.FindStringSubmatch(prompt); m != nil {
		return &taskContractSpec{Checks: []taskCheckSpec{
			{Kind: "extract_field", Path: m[3], Source: m[1], Key: m[2], Suffix: "\n"},
			{Kind: "unchanged", Path: m[4]}, {Kind: "absent", Path: m[5]},
		}, AllowOnePostcheckProbe: m[6] != ""}, nil
	}
	return nil, nil
}

// Verify without following workspace aliases, including aliases introduced
// after the initial snapshot. Only ordinary bounded UTF-8 files are read.
func contractPath(root, raw string) (string, error) {
	if raw == "" || strings.Contains(raw, "\\") || filepath.Clean(filepath.FromSlash(raw)) == "." {
		return "", errors.New("invalid contract relative path")
	}
	for _, part := range strings.Split(raw, "/") {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("non-canonical contract path")
		}
	}
	p, _, e := plannedWritePath(root, filepath.FromSlash(raw))
	if e != nil {
		return "", e
	}
	if p != filepath.Join(root, filepath.FromSlash(raw)) {
		return "", errors.New("contract path is a symbolic alias")
	}
	return p, nil
}
func contractRead(root, raw string) (string, error) {
	p, e := contractPath(root, raw)
	if e != nil {
		return "", e
	}
	st, e := os.Lstat(p)
	if e != nil {
		return "", e
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("contract requires a regular file")
	}
	return readSmall(p)
}
func extractContractField(text, key string) (string, error) {
	if !fieldKeyGrammar.MatchString(key) {
		return "", errors.New("invalid field name")
	}
	found := 0
	value := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, key+"=") {
			found++
			value = strings.TrimPrefix(line, key+"=")
		}
	}
	if found != 1 {
		return "", errors.New("source field must occur exactly once")
	}
	return value, nil
}
func newTaskContract(root, prompt string) (*taskContract, error) {
	spec, e := parseTaskContract(prompt)
	if e != nil || spec == nil {
		return nil, e
	}
	if len(spec.Checks) == 0 || len(spec.Checks) > maxContractChecks {
		return nil, errors.New("contract requires 1–16 checks")
	}
	root, e = filepath.EvalSymlinks(root)
	if e != nil {
		return nil, e
	}
	c := &taskContract{root: root, allowProbe: spec.AllowOnePostcheckProbe}
	if cmd := spec.RequiredCommand; cmd != nil {
		if spec.AllowOnePostcheckProbe || cmd.Program == "" || len(cmd.Args) > 100 {
			return nil, errors.New("invalid required_command or conflicting optional probe")
		}
		resolved, e := exec.LookPath(cmd.Program)
		if e != nil || !filepath.IsAbs(resolved) {
			return nil, errors.New("required command executable unavailable")
		}
		dir := root
		if cmd.Workdir != "" && cmd.Workdir != "." {
			dir, e = contractPath(root, cmd.Workdir)
			if e != nil {
				return nil, e
			}
		}
		st, e := os.Stat(dir)
		if e != nil || !st.IsDir() {
			return nil, errors.New("required command workdir unavailable")
		}
		c.commandKey = commandRecoveryIdentity("run_command", resolved, cmd.Args, dir)
	}
	seen := map[string]bool{}
	positive := false
	for _, s := range spec.Checks {
		p, e := contractPath(root, s.Path)
		if e != nil {
			return nil, fmt.Errorf("contract path %q: %w", s.Path, e)
		}
		if seen[strings.ToLower(p)] {
			return nil, errors.New("duplicate contract target")
		}
		seen[strings.ToLower(p)] = true
		check := taskCheck{spec: s}
		switch s.Kind {
		case "file_equals":
			if s.Content == nil || s.Source != "" || s.Key != "" || s.Suffix != "" || len(*s.Content) > 128<<10 {
				return nil, errors.New("invalid file_equals check")
			}
			check.expected = *s.Content
			positive = true
		case "extract_field":
			if s.Content != nil || s.Source == "" || len(s.Suffix) > 16 {
				return nil, errors.New("invalid extract_field check")
			}
			source, e := contractPath(root, s.Source)
			if e != nil {
				return nil, e
			}
			if strings.EqualFold(source, p) {
				return nil, errors.New("extract source and destination must differ")
			}
			text, e := contractRead(root, s.Source)
			if e != nil {
				return nil, fmt.Errorf("contract source %q: %w", s.Source, e)
			}
			value, e := extractContractField(text, s.Key)
			if e != nil {
				return nil, e
			}
			check.expected = value + s.Suffix
			positive = true
		case "unchanged":
			if s.Content != nil || s.Source != "" || s.Key != "" || s.Suffix != "" {
				return nil, errors.New("invalid unchanged check")
			}
			text, e := contractRead(root, s.Path)
			if e != nil {
				return nil, fmt.Errorf("contract protected file %q: %w", s.Path, e)
			}
			check.digest = sha256.Sum256([]byte(text))
		case "absent":
			if s.Content != nil || s.Source != "" || s.Key != "" || s.Suffix != "" {
				return nil, errors.New("invalid absent check")
			}
			if _, e := os.Lstat(p); !os.IsNotExist(e) {
				return nil, fmt.Errorf("contract absent target %q already exists or is inaccessible", s.Path)
			}
		default:
			return nil, fmt.Errorf("unsupported task contract check %q", s.Kind)
		}
		if s.Kind == "file_equals" || s.Kind == "extract_field" {
			check.digest = sha256.Sum256([]byte(check.expected))
			check.expected = ""
		}
		c.checks = append(c.checks, check)
	}
	if !positive {
		return nil, errors.New("contract requires at least one positive output check")
	}
	return c, nil
}
func (c *taskContract) check(root string) []runcontrol.AcceptanceCheck {
	if c == nil {
		return nil
	}
	root, e := filepath.EvalSymlinks(root)
	if e != nil || root != c.root {
		return []runcontrol.AcceptanceCheck{{Label: "contract workspace changed", Passed: false}}
	}
	out := make([]runcontrol.AcceptanceCheck, 0, len(c.checks))
	for _, check := range c.checks {
		s := check.spec
		pass := false
		if s.Kind == "absent" {
			p, e := contractPath(root, s.Path)
			if e == nil {
				_, e = os.Lstat(p)
				pass = os.IsNotExist(e)
			}
		} else if text, e := contractRead(root, s.Path); e == nil {
			if s.Kind == "unchanged" {
				pass = sha256.Sum256([]byte(text)) == check.digest
			} else {
				pass = sha256.Sum256([]byte(text)) == check.digest
			}
		}
		// Do not reveal the expected value, digest, or arbitrary file contents
		// in a completion hint. The agent must obtain evidence via tools.
		out = append(out, runcontrol.AcceptanceCheck{Label: s.Kind + " " + s.Path, Passed: pass})
	}
	if c.commandKey != "" {
		out = append(out, runcontrol.AcceptanceCheck{Label: "user-required exact command after last possible mutation", Passed: c.commandEvidence != "", EvidenceID: c.commandEvidence})
	}
	return out
}

// No verification process is spawned here. Only executor-owned observations
// can satisfy the declared command; any possible later mutation revokes it.
func (c *taskContract) observe(ev ToolEvidence) {
	if c == nil || c.commandKey == "" {
		return
	}
	if memoryMayChange(ev.Tool) || ev.Tool == "job_status" {
		c.commandEvidence = ""
	}
	if ev.Tool == "run_command" && ev.Status == "finished" && ev.ExitCode != nil && *ev.ExitCode == 0 && ev.recoveryKey == c.commandKey && ev.ID != "" {
		c.commandEvidence = ev.ID
	}
}
func allContractChecksPass(checks []runcontrol.AcceptanceCheck) bool {
	if len(checks) == 0 {
		return false
	}
	for _, check := range checks {
		if !check.Passed {
			return false
		}
	}
	return true
}
func (c *taskContract) optionalProbeEligible(root, mode string, t ToolCall, execution *runcontrol.Execution) bool {
	return c != nil && c.allowProbe && !c.probeUsed && (mode == "goal" || mode == "planned") && t.Function.Name == "run_command" && execution.FailureHint() == "" && allContractChecksPass(c.check(root))
}

func textDigest(text string) string {
	d := sha256.Sum256([]byte(text))
	return hex.EncodeToString(d[:])
}
func (c *taskContract) baseline() *taskstate.ContractBaseline {
	if c == nil {
		return nil
	}
	b := &taskstate.ContractBaseline{Version: 1}
	for _, check := range c.checks {
		b.Digests = append(b.Digests, hex.EncodeToString(check.digest[:]))
	}
	return b
}

// Never recapture the initial acceptance baseline during recovery.
func restoreTaskContract(root, prompt string, b *taskstate.ContractBaseline) (*taskContract, error) {
	spec, err := parseTaskContract(prompt)
	if err != nil {
		return nil, err
	}
	if spec == nil {
		if b != nil {
			return nil, errors.New("unexpected contract baseline")
		}
		return nil, nil
	}
	if b == nil || b.Version != 1 || len(spec.Checks) == 0 || len(spec.Checks) > maxContractChecks || len(b.Digests) != len(spec.Checks) || spec.RequiredCommand != nil || spec.AllowOnePostcheckProbe {
		return nil, errors.New("missing or unsupported original contract baseline")
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	c := &taskContract{root: root}
	seen := map[string]bool{}
	positive := false
	for i, sp := range spec.Checks {
		p, e := contractPath(root, sp.Path)
		if e != nil {
			return nil, e
		}
		if seen[strings.ToLower(p)] {
			return nil, errors.New("duplicate contract target")
		}
		seen[strings.ToLower(p)] = true
		raw, e := hex.DecodeString(b.Digests[i])
		if e != nil || len(raw) != 32 {
			return nil, errors.New("invalid contract digest")
		}
		ch := taskCheck{spec: sp}
		copy(ch.digest[:], raw)
		switch sp.Kind {
		case "file_equals":
			if sp.Content == nil || sha256.Sum256([]byte(*sp.Content)) != ch.digest {
				return nil, errors.New("contract literal baseline mismatch")
			}
			positive = true
		case "extract_field":
			text, e := contractRead(root, sp.Source)
			if e != nil {
				return nil, e
			}
			value, e := extractContractField(text, sp.Key)
			if e != nil || sha256.Sum256([]byte(value+sp.Suffix)) != ch.digest {
				return nil, errors.New("original source field changed; cannot resume")
			}
			positive = true
		case "unchanged":
			text, e := contractRead(root, sp.Path)
			if e != nil || sha256.Sum256([]byte(text)) != ch.digest {
				return nil, errors.New("protected file changed; cannot resume")
			}
		case "absent":
			if _, e := os.Lstat(p); !os.IsNotExist(e) {
				return nil, errors.New("forbidden path appeared; cannot resume")
			}
		default:
			return nil, errors.New("unknown contract check")
		}
		c.checks = append(c.checks, ch)
	}
	if !positive {
		return nil, errors.New("contract has no positive check")
	}
	return c, nil
}
