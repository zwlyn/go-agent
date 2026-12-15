package main

import (
	"crypto/sha256"
	"encoding/json"
	"opencode-studio/internal/taskstate"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"
)

// Routing is a conservative hint, never an immutable acceptance contract.
var repairIntentPattern = regexp.MustCompile(`(?i)\b(fix|repair|debug|bug|bugs|defect|defects|broken)\b`)
var crossComponentPattern = regexp.MustCompile(`(?i)\b(all|multiple|several|across|between|interacting|related|both|two|three)\b[^\n.!?]{0,70}\b(modules?|components?|files?|services?|subsystems?|constraints?|stages?)\b|\b(modules?|components?|services?|subsystems?)\b[^\n.!?]{0,45}\b(interact|interdepend|together)\w*\b`)
var obligationPattern = regexp.MustCompile(`(?i)\b(must|shall|required|preserve|retain|without breaking|do not|should not|cannot|ensure)\b|必须|不得|不能|保留|保持|确保|禁止`)

func assumptionProse(task string) string {
	var b strings.Builder
	fenced := false
	for _, line := range strings.Split(task, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			fenced = !fenced
			continue
		}
		if !fenced {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}
func assumptionRepairIntent(task string) bool {
	s := assumptionProse(task)
	return repairIntentPattern.MatchString(s) || strings.Contains(s, "修复") || strings.Contains(s, "故障") || strings.Contains(s, "缺陷") || strings.Contains(s, "纠正")
}
func assumptionScopedRisk(task string) bool {
	if !assumptionRepairIntent(task) {
		return false
	}
	s := assumptionProse(task)
	if crossComponentPattern.MatchString(s) {
		return true
	}
	for _, word := range []string{"多个模块", "多模块", "各模块", "所有模块", "跨模块", "跨文件", "多个文件", "多个组件", "相互影响", "联动约束"} {
		if strings.Contains(s, word) {
			return true
		}
	}
	return utf8.RuneCountInString(s) >= 100 && len(obligationPattern.FindAllStringIndex(s, -1)) >= 2
}

// Use executor-owned persisted file results, not mutable model checklists.
// Test-name exclusion is a heuristic to avoid escalating simple repairs.
func assumptionChangedSources(task *taskstate.State) int {
	if task == nil {
		return 0
	}
	paths := map[string]bool{}
	for _, r := range task.Records {
		if r.Status != "finished" || !resumeMutation(r.Tool) || r.ResultPath == "" || r.ResultSHA256 == "" {
			continue
		}
		p := filepath.ToSlash(filepath.Clean(r.ResultPath))
		if runtime.GOOS == "windows" {
			p = strings.ToLower(p)
		}
		n := strings.ToLower(filepath.Base(p))
		l := "/" + strings.ToLower(p) + "/"
		if strings.Contains(l, "/tests/") || strings.Contains(l, "/test/") || strings.Contains(l, "/__tests__/") || strings.HasPrefix(n, "test_") || strings.HasSuffix(n, "_test.go") || strings.Contains(n, ".test.") || strings.Contains(n, ".spec.") || n == "smoke.py" {
			continue
		}
		paths[p] = true
		if len(paths) >= 2 {
			return len(paths)
		}
	}
	return len(paths)
}

const assumptionBuilderPrompt = " For a substantial repair, distinguish user requirements and input/config constraints from existing implementation assumptions (including comments). Before editing (or before further edits), identify the relevant cross-component invariants and uncertain assumptions from actual project evidence. Challenge assumptions that could explain the defect; do not invent requirements or blindly change documented behavior. Verify interacting constraints and boundary cases with independent expected results, not assertions copied from the repaired implementation. Keep this within the existing checklist and tool batches."
const assumptionReviewerPrompt = " For this substantial repair, distinguish explicit user requirements and observed input/config constraints from assumptions in the old code or builder's tests. Early file observations are historical, not current content. Check whether actual evidence addresses relevant interacting constraints and boundary cases, including independently derived expected behavior. If an assumption is contradicted by available evidence or a material explicit requirement lacks proof, return NEEDS_WORK with the specific gap. Do not demand speculative hidden requirements, an arbitrary algorithm change, or unrelated testing. A comment is not conclusive evidence in code being repaired."

// Bounded early source observations plus the valid final command and recent
// evidence. Retained reads are historical, not proof of current contents.
func retainAssumptionEvidence(evidence []ToolEvidence, limit int, anchor string) []ToolEvidence {
	if limit < 5 || len(evidence) <= limit {
		return retainEvidenceAnchor(evidence, limit, anchor)
	}
	keep := map[int]bool{}
	seen := map[string]bool{}
	for i, e := range evidence {
		if e.ID == anchor && anchor != "" {
			keep[i] = true
		}
		if len(seen) >= 3 || e.Tool != "read_file" || e.Status != "finished" {
			continue
		}
		var a struct {
			Path string `json:"path"`
		}
		if json.Unmarshal([]byte(e.Input), &a) != nil || a.Path == "" || seen[a.Path] {
			continue
		}
		seen[a.Path] = true
		keep[i] = true
	}
	for i := len(evidence) - 1; i >= 0 && len(keep) < limit; i-- {
		keep[i] = true
	}
	out := make([]ToolEvidence, 0, limit)
	for i, e := range evidence {
		if keep[i] {
			out = append(out, e)
		}
	}
	return out
}

// A new checklist claim is not new execution evidence. Avoid paying for an
// identical rejected review packet on the next text-only completion attempt.
func assumptionEvidenceDigest(evidence []ToolEvidence) [32]byte {
	h := sha256.New()
	for _, e := range evidence {
		if e.Tool == "todowrite" {
			continue
		}
		raw, _ := json.Marshal(e)
		h.Write(raw)
		h.Write([]byte{0})
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}
