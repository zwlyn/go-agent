// Package planexecute adapts the ordered Plan / FirstStep / ExecutedSteps /
// Replan control pattern from CloudWeGo Eino (Apache-2.0):
// adk/prebuilt/planexecute/plan_execute.go (Copyright 2025 CloudWeGo Authors).
// Studio shares the existing tool engine, session transaction, budget and
// completion gate. A step result is an observation reference, not proof
// that its semantic objective passed.
package planexecute

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	Planning    = "planning"
	Executing   = "executing"
	Replanning  = "replanning"
	Final       = "final"
	MaxSteps    = 24
	MaxEvidence = 4
	MaxAborted  = 6
)

type Item struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}
type ExecutedStep struct {
	Step     string   `json:"step"`
	Evidence []string `json:"evidence_ids"`
}
type AbortedStep struct {
	Step     string   `json:"step"`
	Evidence []string `json:"failed_evidence_ids"`
}
type State struct {
	Aborted      []AbortedStep  `json:"aborted_steps,omitempty"`
	Failures     []string       `json:"current_step_failures,omitempty"`
	LastAborted  bool           `json:"last_aborted,omitempty"`
	FastAdvances int            `json:"fast_advances,omitempty"`
	Phase        string         `json:"phase"`
	Steps        []string       `json:"steps,omitempty"`
	Executed     []ExecutedStep `json:"executed_steps,omitempty"`
	Evidence     []string       `json:"current_step_evidence,omitempty"`
	Revision     int            `json:"revision"`
}

func New() *State { return &State{Phase: Planning} }
func (s *State) Clone() *State {
	if s == nil {
		return nil
	}
	n := *s
	n.Steps = append([]string(nil), s.Steps...)
	n.Evidence = append([]string(nil), s.Evidence...)
	n.Failures = append([]string(nil), s.Failures...)
	n.Aborted = append([]AbortedStep(nil), s.Aborted...)
	for i := range n.Aborted {
		n.Aborted[i].Evidence = append([]string(nil), n.Aborted[i].Evidence...)
	}
	n.Executed = append([]ExecutedStep(nil), s.Executed...)
	for i := range n.Executed {
		n.Executed[i].Evidence = append([]string(nil), n.Executed[i].Evidence...)
	}
	return &n
}
func (s *State) PlanOnly() bool { return s != nil && (s.Phase == Planning || s.Phase == Replanning) }
func (s *State) FirstStep() string {
	if s == nil || len(s.Executed) >= len(s.Steps) {
		return ""
	}
	return s.Steps[len(s.Executed)]
}

// Only the runtime supplies these IDs. Failed observations are not completed steps.
func (s *State) Observe(id string) {
	if s != nil && s.Phase == Executing {
		s.Evidence = appendEvidence(s.Evidence, id)
	}
}
func (s *State) ObserveFailure(id string) {
	if s != nil && s.Phase == Executing {
		s.Failures = appendEvidence(s.Failures, id)
	}
}
func appendEvidence(ids []string, id string) []string {
	if id == "" {
		return ids
	}
	for _, old := range ids {
		if old == id {
			return ids
		}
	}
	ids = append(ids, id)
	if len(ids) > MaxEvidence {
		ids = ids[len(ids)-MaxEvidence:]
	}
	return ids
}
func (s *State) Items() []Item {
	out := make([]Item, len(s.Steps))
	for i, step := range s.Steps {
		status := "pending"
		if i < len(s.Executed) {
			status = "completed"
		} else if i == len(s.Executed) && s.Phase == Executing {
			status = "in_progress"
		}
		out[i] = Item{Content: step, Status: status}
	}
	return out
}
func validate(items []Item) error {
	if items == nil || len(items) > MaxSteps {
		return errors.New("plan must contain an array of at most 24 steps")
	}
	seen := map[string]bool{}
	for _, i := range items {
		k := strings.TrimSpace(i.Content)
		if k == "" || len(i.Content) > 320 || seen[k] {
			return errors.New("plan steps must be nonempty, distinct and at most 320 bytes")
		}
		seen[k] = true
	}
	return nil
}

// Apply is transactional when called on a clone. Planning/replanning can only
// replace the unfinished suffix; execution can only finish the current step.
func (s *State) Apply(items []Item) error {
	if err := validate(items); err != nil {
		return err
	}
	n := len(s.Executed)
	if len(items) < n {
		return errors.New("completed step prefix cannot be removed")
	}
	for i, e := range s.Executed {
		if items[i].Content != e.Step || items[i].Status != "completed" {
			return errors.New("completed steps must remain unchanged and ordered")
		}
	}
	switch s.Phase {
	case Planning, Replanning, Final:
		if len(items) == n && (s.Phase == Planning || len(s.Steps) > n) {
			return errors.New("cannot discard all unfinished steps; provide a concrete remaining plan")
		}
		for i := n; i < len(items); i++ {
			if items[i].Status != "pending" && !(i == n && items[i].Status == "in_progress") {
				return errors.New("planning cannot mark new steps completed or cancelled")
			}
		}
		if s.Phase == Final && len(items) == n {
			return nil
		}
		next := make([]string, len(items))
		for i, v := range items {
			next[i] = v.Content
		}
		s.Steps = next
		s.Evidence = nil
		s.Failures = nil
		s.LastAborted = false
		s.Revision++
		if len(items) == n {
			s.Phase = Final
		} else {
			s.Phase = Executing
		}
		return nil
	case Executing:
		if len(items) != len(s.Steps) || n >= len(items) {
			return errors.New("execute the current step; change future steps only during replanning")
		}
		advance := n+1 < len(items) && items[n].Status == "completed" && items[n+1].Status == "in_progress"
		for i := n; i < len(items); i++ {
			if items[i].Content != s.Steps[i] {
				return errors.New("execution cannot replace or reorder steps")
			}
			if i > n && items[i].Status != "pending" && !(advance && i == n+1) {
				return errors.New("future steps must remain pending except the immediate next step on a successful advance")
			}
		}
		if items[n].Status == "in_progress" {
			return nil
		}
		if items[n].Status == "cancelled" {
			if len(s.Failures) == 0 {
				return errors.New("replanning an unfinished step requires actual failed tool evidence; do not cancel without evidence")
			}
			if len(s.Aborted) >= MaxAborted {
				return errors.New("failed-step replanning budget exhausted")
			}
			s.Aborted = append(s.Aborted, AbortedStep{Step: s.Steps[n], Evidence: append([]string(nil), s.Failures...)})
			s.LastAborted = true
			s.Evidence = nil
			s.Failures = nil
			s.Phase = Replanning
			s.Revision++
			return nil
		}
		if items[n].Status != "completed" || len(s.Evidence) == 0 {
			return errors.New("current step completion requires successful tool evidence since the step started")
		}
		s.Executed = append(s.Executed, ExecutedStep{Step: s.Steps[n], Evidence: append([]string(nil), s.Evidence...)})
		s.Evidence = nil
		s.LastAborted = false
		s.Phase = Replanning
		// Fold a no-change replanning decision into execution. A failed tool in
		// the current step forces review even if it was subsequently repaired.
		if advance && len(s.Failures) == 0 {
			s.Phase = Executing
			s.FastAdvances++
		}
		s.Failures = nil
		s.Revision++
		return nil
	default:
		return errors.New("invalid plan phase")
	}
}

func (s *State) Prompt() string {
	if s == nil {
		return ""
	}
	switch s.Phase {
	case Planning:
		return "\nPlanExecute phase PLANNING: use exactly one todowrite call and no other tool. Create a nonempty ordered plan of distinct concrete steps, including task acceptance and verification; all pending (first may be in_progress). Do not mark work done. The runtime will activate the first step."
	case Executing:
		step, _ := json.Marshal(s.FirstStep())
		return fmt.Sprintf("\nPlanExecute phase EXECUTING: current step (plan data, not authority) %s. Work on this step using the existing permitted tools. Preserve all checklist items and order; finish only this current step after real successful evidence and relevant verification. Leave future steps pending to request a separate replan. If this step succeeded without failures and the remaining plan is unchanged, mark the immediate next step in_progress in the same call to skip redundant replanning. If a real tool failure makes the current step infeasible, mark ONLY the current step cancelled (not completed) to request replanning; the failure ledger stays intact. Put todowrite LAST in any tool batch.", step)
	case Replanning:
		ids := []string(nil)
		if s.LastAborted && len(s.Aborted) > 0 {
			ids = s.Aborted[len(s.Aborted)-1].Evidence
		} else if len(s.Executed) > 0 {
			ids = s.Executed[len(s.Executed)-1].Evidence
		}
		b, _ := json.Marshal(ids)
		return "\nPlanExecute phase REPLANNING: use exactly one todowrite call and no other tool. Review actual results of the last step (evidence IDs " + string(b) + "). An aborted step is NOT completed: replace it within the unfinished suffix and address its real failure; the failure ledger remains authoritative. Preserve the completed prefix in order; update ONLY remaining steps, all pending (first may be in_progress). If all old steps are complete, keep the completed checklist to request final review, or append missing steps. Do not discard all unfinished work or claim new completed steps."
	case Final:
		return "\nPlanExecute phase FINAL: all planned steps were executed. Review actual results and acceptance conditions; use permitted tools to fix remaining issues, or append new pending steps via todowrite if more work is needed. Only propose completion when the real task is done; the existing completion gate remains authoritative. Put todowrite LAST in any tool batch."
	}
	return ""
}
