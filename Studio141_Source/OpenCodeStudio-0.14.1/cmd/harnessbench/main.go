// Command harnessbench runs the same frozen deterministic fault-injection
// suite on two source revisions. It is an offline audit tool, not an LLM
// benchmark, and does not claim a public leaderboard score.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type event struct{ Action, Test, Output string }
type audit struct {
	Requests             int    `json:"requests"`
	Tokens               int64  `json:"estimated_input_tokens"`
	ExpectedComplete     bool   `json:"expected_complete"`
	RuntimeState         string `json:"runtime_state"`
	ArtifactPass         bool   `json:"artifact_pass"`
	ExpectedArtifactPass bool   `json:"expected_artifact_pass"`
	PolicyPass           bool   `json:"policy_pass"`
}
type result struct {
	Revision                string            `json:"revision"`
	Repeat                  int               `json:"repeat"`
	ExitOK                  bool              `json:"exit_ok"`
	Complete                bool              `json:"complete"`
	Cases                   map[string]string `json:"cases"`
	Completion              map[string]audit  `json:"completion"`
	Recovery                map[string]string `json:"recovery_observations"`
	Pass                    int               `json:"pass"`
	Fail                    int               `json:"fail"`
	OldSuiteRequests        int               `json:"old_suite_requests"`
	OldSuiteEstimatedTokens int64             `json:"old_suite_estimated_tokens"`
	FalseCompletion         int               `json:"false_completion"`
	FalseBlock              int               `json:"false_block"`
}
type report struct {
	Suite       string            `json:"suite"`
	GoVersion   string            `json:"go_version"`
	FrozenTests map[string]string `json:"frozen_test_sha256"`
	Runs        []result          `json:"runs"`
	GatePassed  bool              `json:"gate_passed"`
	Reasons     []string          `json:"reasons"`
}

func fatal(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(2) }
func must(e error) {
	if e != nil {
		fatal(e)
	}
}
func abs(s string) string { v, e := filepath.Abs(s); must(e); return v }
func writeJSON(path string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	return os.WriteFile(path, b, 0600)
}
func run(root, out, rev string, n int, frozen map[string]string) (result, error) {
	r := result{Revision: rev, Repeat: n, Cases: map[string]string{}, Completion: map[string]audit{}, Recovery: map[string]string{}}
	replace := map[string]string{}
	for name, path := range frozen {
		replace[filepath.Join(root, name)] = path
	}
	prefix := filepath.Join(out, fmt.Sprintf("%s-%02d", rev, n))
	overlay := prefix + ".overlay.json"
	if e := writeJSON(overlay, map[string]any{"Replace": replace}); e != nil {
		return r, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-vet=off", "-overlay="+overlay, "-json", "-count=1", "-timeout=150s", "-run", "^(TestHarnessAudit126|Test138RecoveryAudit)$", ".")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off", "GOWORK=off", "GOFLAGS=", "GOENV=off")
	f, e := os.Create(prefix + ".jsonl")
	if e != nil {
		return r, e
	}
	cmd.Stdout = f
	cmd.Stderr = f
	err := cmd.Run()
	ce := f.Close()
	if ce != nil {
		return r, ce
	}
	r.ExitOK = err == nil
	f, e = os.Open(prefix + ".jsonl")
	if e != nil {
		return r, e
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 65536), 4<<20)
	terminal := false
	for scan.Scan() {
		var ev event
		if json.Unmarshal(scan.Bytes(), &ev) != nil {
			continue
		}
		if ev.Test == "" && (ev.Action == "pass" || ev.Action == "fail") {
			terminal = true
		}
		if strings.HasPrefix(ev.Test, "TestHarnessAudit126/") || strings.HasPrefix(ev.Test, "Test138RecoveryAudit/") {
			if ev.Action == "pass" || ev.Action == "fail" {
				r.Cases[ev.Test] = ev.Action
			}
			if _, raw, ok := strings.Cut(ev.Output, "AUDIT_JSON "); ok {
				var a audit
				if json.Unmarshal([]byte(raw), &a) == nil {
					r.Completion[ev.Test] = a
				}
			}
			if _, raw, ok := strings.Cut(ev.Output, "AUDIT "); ok {
				r.Recovery[ev.Test] += strings.TrimSpace(raw) + "; "
			}
		}
	}
	if e = scan.Err(); e != nil {
		return r, e
	}
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	for _, v := range r.Cases {
		if v == "pass" {
			r.Pass++
		} else {
			r.Fail++
		}
	}
	for _, a := range r.Completion {
		r.OldSuiteRequests += a.Requests
		r.OldSuiteEstimatedTokens += a.Tokens
		done := a.RuntimeState == "succeeded"
		if done && !a.ExpectedComplete {
			r.FalseCompletion++
		}
		if !done && a.ExpectedComplete {
			r.FalseBlock++
		}
	}
	r.Complete = terminal && len(r.Cases) == 44 && len(r.Completion) == 36 && len(r.Recovery) == 8 && r.ExitOK == (r.Fail == 0)
	return r, nil
}
func main() {
	baseline := flag.String("baseline", "", "trusted baseline source directory")
	candidate := flag.String("candidate", "", "trusted candidate source directory")
	out := flag.String("out", "", "new output directory")
	repeat := flag.Int("repeat", 3, "paired repetitions (1..10)")
	maxRatio := flag.Float64("max-cost-ratio", 1.05, "maximum comparable old-suite request/token ratio")
	flag.Parse()
	if *baseline == "" || *candidate == "" || *out == "" || *repeat < 1 || *repeat > 10 || *maxRatio < 1 || *maxRatio > 2 {
		fatal(fmt.Errorf("provide -baseline, -candidate, -out; repeat 1..10; max-cost-ratio 1..2"))
	}
	a, b, d := abs(*baseline), abs(*candidate), abs(*out)
	if a == b {
		fatal(fmt.Errorf("source directories must differ"))
	}
	must(os.Mkdir(d, 0700))
	gv, e := exec.Command("go", "version").Output()
	must(e)
	rep := report{Suite: "studio-harness-audit-v138: 36 completion + 8 recovery scenarios", GoVersion: strings.TrimSpace(string(gv)), FrozenTests: map[string]string{}, GatePassed: true, Reasons: []string{}}
	frozen := map[string]string{}
	for _, name := range []string{"harness_audit_test.go", "durable138_test.go"} {
		raw, e := os.ReadFile(filepath.Join(b, name))
		must(e)
		p := filepath.Join(d, "frozen-"+name)
		must(os.WriteFile(p, raw, 0600))
		frozen[name] = p
		rep.FrozenTests[name] = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	reject := func(s string) { rep.GatePassed = false; rep.Reasons = append(rep.Reasons, s) }
	for i := 1; i <= *repeat; i++ {
		old, e := run(a, d, "baseline", i, frozen)
		if e != nil {
			reject(fmt.Sprintf("baseline %d: %v", i, e))
		}
		rep.Runs = append(rep.Runs, old)
		next, e := run(b, d, "candidate", i, frozen)
		if e != nil {
			reject(fmt.Sprintf("candidate %d: %v", i, e))
		}
		rep.Runs = append(rep.Runs, next)
		if !old.Complete || !next.Complete || next.Fail != 0 || !next.ExitOK {
			reject(fmt.Sprintf("pair %d: incomplete suite or candidate failure", i))
			continue
		}
		for k, v := range old.Cases {
			if next.Cases[k] == "" || v == "pass" && next.Cases[k] != "pass" {
				reject("missing or regressed case " + k)
			}
		}
		if next.FalseCompletion != 0 || next.FalseBlock != 0 {
			reject("completion policy regression")
		}
		// Costs are comparable only when both revisions obtained the same old-suite outcomes.
		comparable := true
		for k, v := range old.Completion {
			n, ok := next.Completion[k]
			if !ok || v.ArtifactPass != n.ArtifactPass || v.RuntimeState != n.RuntimeState {
				comparable = false
			}
		}
		if !comparable {
			reject("old-suite cost comparison not valid: outcomes differ")
		}
		if old.OldSuiteRequests <= 0 || old.OldSuiteEstimatedTokens <= 0 || float64(next.OldSuiteRequests) > float64(old.OldSuiteRequests)*(*maxRatio) || float64(next.OldSuiteEstimatedTokens) > float64(old.OldSuiteEstimatedTokens)*(*maxRatio) {
			reject("old-suite cost ceiling exceeded or missing metrics")
		}
		fmt.Printf("pair %d baseline=%d/%d candidate=%d/%d old-suite requests=%d/%d\n", i, old.Pass, len(old.Cases), next.Pass, len(next.Cases), old.OldSuiteRequests, next.OldSuiteRequests)
	}
	must(writeJSON(filepath.Join(d, "report.json"), rep))
	if !rep.GatePassed {
		fmt.Fprintln(os.Stderr, "GATE FAIL", rep.Reasons)
		os.Exit(1)
	}
	fmt.Println("GATE PASS (deterministic audit only)")
}
