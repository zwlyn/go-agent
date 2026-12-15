package runcontrol

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Execution owns per-turn completion policy; it has no I/O, provider or storage
// dependencies. Only actual adapter outcomes may change the failure ledger.
type Execution struct {
	required         bool
	usedChecklist    bool
	workEvidence     bool
	failures         map[string]Failure
	previous         string
	stagnant, nudges int
	failureSequence  int
	acceptance       []AcceptanceCheck
	advisories       []FailureSnapshot
}
type Failure struct {
	Label, ID string
	Sequence  int
}
type ChecklistItem struct{ Content, Status string }

// AcceptanceCheck is supplied by a deterministic, user-owned verifier, never
// by a model response. It describes a bounded check without expected contents.
type AcceptanceCheck struct {
	Label      string `json:"label"`
	Passed     bool   `json:"passed"`
	EvidenceID string `json:"evidenceId,omitempty"`
}

func (x *Execution) SetAcceptance(checks []AcceptanceCheck) {
	x.acceptance = append([]AcceptanceCheck(nil), checks...)
}
func (x *Execution) RecordAdvisory(scope, label, id string) {
	x.failureSequence++
	x.advisories = append(x.advisories, FailureSnapshot{Scope: scope, Label: label, ID: id, Sequence: x.failureSequence})
}

type Completion struct {
	Ready        bool
	Hint, Reason string
	Attempt      int
}

func NewExecution(required bool) *Execution {
	return &Execution{required: required, failures: map[string]Failure{}}
}
func (x *Execution) Observe(tool, status, id string, critical bool) {
	x.ObserveScoped(tool, status, id, critical, tool, tool, true)
}

// A successful operation only resolves failures with matching recovery identity.
func (x *Execution) ObserveScoped(tool, status, id string, critical bool, scope, label string, canResolve bool) {
	if status == "finished" {
		switch tool {
		case "todowrite":
			x.usedChecklist = true
		case "job_status", "job_cancel", "ask_user", "question":
		default:
			x.workEvidence = true
		}
	}
	if !critical {
		return
	}
	switch status {
	case "failed":
		x.failureSequence++
		x.failures[scope] = Failure{Label: label, ID: id, Sequence: x.failureSequence}
	case "finished":
		if canResolve {
			delete(x.failures, scope)
		}
	}
}

// Called only for executor-proven, strictly stronger equivalent validation.
func (x *Execution) ResolveEquivalent(scope string) { delete(x.failures, scope) }
func (x *Execution) ResolvePreflight(tool string)   { delete(x.failures, tool+":preflight") }
func (x *Execution) ResetContinuation()             { x.previous = ""; x.stagnant = 0; x.nudges = 0 }
func (x *Execution) FailureHint() string {
	if len(x.failures) == 0 {
		return ""
	}
	keys := make([]string, 0, len(x.failures))
	for k := range x.failures {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return x.failures[keys[i]].Sequence > x.failures[keys[j]].Sequence })
	var a []string
	for _, k := range keys[:min(8, len(keys))] {
		a = append(a, fmt.Sprintf("%s (evidence %s)", x.failures[k].Label, x.failures[k].ID))
	}
	if len(keys) > 8 {
		a = append(a, fmt.Sprintf("%d additional unresolved failures; inspect earlier tool results in history", len(keys)-8))
	}
	return strings.Join(a, ", ")
}

// A final answer is a proposal, not proof of completion. Normal chat retains
// lightweight semantics until a checklist is actually used. Explicit goal mode
// requires a non-empty fully completed checklist. A cancelled item is not done.
func (x *Execution) blockers(text string, todo []ChecklistItem, jobs string) []string {
	tracked := x.required || x.usedChecklist || len(todo) > 0
	var blockers []string
	if strings.TrimSpace(text) == "" {
		blockers = append(blockers, "final reply is empty")
	}
	if x.required && !x.workEvidence {
		blockers = append(blockers, "no successful non-checklist tool evidence for this goal")
	}
	if tracked {
		ready := len(todo) > 0
		for _, t := range todo {
			if t.Status != "completed" {
				ready = false
			}
		}
		if !ready {
			blockers = append(blockers, "goal checklist is missing or incomplete")
		}

		if jobs != "" {
			blockers = append(blockers, jobs)
		}
	}
	for _, check := range x.acceptance {
		if !check.Passed {
			blockers = append(blockers, "task contract check failed: "+check.Label)
		}
	}
	if f := x.FailureHint(); f != "" {
		blockers = append(blockers, "unresolved execution errors: "+f)
	}
	return blockers
}

func completionHint(reason string) string {
	return "\nThe runtime rejected the proposed completion: " + reason + ". Continue the original user task with actual evidence. Fix the underlying problem or explain what blocks you. Never invent results, repeat unknown side effects, or bypass permissions."
}

// Refresh only the current facts after a tool batch. Does not consume a
// continuation attempt, clear failure records, or reset stagnation counters.
func (x *Execution) RefreshCompletionHint(todo []ChecklistItem, jobs string) string {
	blockers := x.blockers("tool batch returned", todo, jobs)
	if len(blockers) == 0 {
		return ""
	}
	return completionHint(strings.Join(blockers, "; "))
}

func (x *Execution) Assess(text string, todo []ChecklistItem, jobs string) Completion {
	blockers := x.blockers(text, todo, jobs)
	if len(blockers) == 0 {
		return Completion{Ready: true}
	}
	// Evidence IDs differ on every call; compare structural failure names so
	// repeated failures cannot manufacture progress by generating new IDs.
	names := make([]string, 0, len(x.failures))
	for k := range x.failures {
		names = append(names, k)
	}
	sort.Strings(names)
	stableTodos, stableChecks := stableCompletionState(todo, x.acceptance)
	raw, _ := json.Marshal(struct {
		Todos      []ChecklistItem
		Failures   []string
		Jobs       string
		Empty      bool
		Evidence   bool
		Acceptance []AcceptanceCheck
	}{stableTodos, names, jobs, strings.TrimSpace(text) == "", x.workEvidence, stableChecks})
	sig := string(raw)
	if sig == x.previous {
		x.stagnant++
	} else {
		x.stagnant = 0
		x.previous = sig
	}
	reason := strings.Join(blockers, "; ")
	if x.stagnant >= 2 || x.nudges >= 6 {
		return Completion{Reason: reason}
	}
	x.nudges++
	return Completion{Attempt: x.nudges, Hint: completionHint(reason)}
}

// ExecutionSnapshot is a durable observational copy of the current completion
// gate. It cannot restore or reset a live execution or authorize a retry.
type ExecutionSnapshot struct {
	Required      bool              `json:"required"`
	UsedChecklist bool              `json:"usedChecklist"`
	WorkEvidence  bool              `json:"workEvidence"`
	Failures      []FailureSnapshot `json:"failures,omitempty"`
	Continuations int               `json:"continuations"`
	Acceptance    []AcceptanceCheck `json:"acceptance,omitempty"`
	Advisories    []FailureSnapshot `json:"advisories,omitempty"`
}
type FailureSnapshot struct {
	Scope    string `json:"scope"`
	Label    string `json:"label"`
	ID       string `json:"evidenceId"`
	Sequence int    `json:"sequence"`
}

func (x *Execution) Snapshot() ExecutionSnapshot {
	v := ExecutionSnapshot{Required: x.required, UsedChecklist: x.usedChecklist, WorkEvidence: x.workEvidence, Continuations: x.nudges, Acceptance: append([]AcceptanceCheck(nil), x.acceptance...), Advisories: append([]FailureSnapshot(nil), x.advisories...)}
	for scope, f := range x.failures {
		v.Failures = append(v.Failures, FailureSnapshot{Scope: scope, Label: f.Label, ID: f.ID, Sequence: f.Sequence})
	}
	sort.Slice(v.Failures, func(i, j int) bool { return v.Failures[i].Sequence < v.Failures[j].Sequence })
	return v
}

// ResumeExecution restores only the observational failure/checklist ledger of a
// validated safe-boundary task. Prior acceptance checks are NOT reinstated;
// the caller must reject contracts whose original baseline cannot be restored.
func ResumeExecution(v ExecutionSnapshot) *Execution {
	x := NewExecution(v.Required)
	x.usedChecklist = v.UsedChecklist
	// Prior evidence is historical; require a fresh observation on continuation.
	x.workEvidence = false
	x.nudges = v.Continuations
	x.advisories = append([]FailureSnapshot(nil), v.Advisories...)
	for _, f := range v.Failures {
		x.failures[f.Scope] = Failure{Label: f.Label, ID: f.ID, Sequence: f.Sequence}
		x.failureSequence = max(x.failureSequence, f.Sequence)
	}
	for _, f := range v.Advisories {
		x.failureSequence = max(x.failureSequence, f.Sequence)
	}
	return x
}
