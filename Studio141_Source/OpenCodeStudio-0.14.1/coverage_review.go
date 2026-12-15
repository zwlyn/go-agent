package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Extract explicit user-authored multi-item acceptance/defect sections only.
// Never allow the builder's mutable checklist to replace original requirements.
type coverageCriterion struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}
type coverageResult struct {
	ID       string   `json:"id"`
	Status   string   `json:"status"`
	Evidence []string `json:"evidence_ids"`
	Reason   string   `json:"reason"`
}

var coverageBullet = regexp.MustCompile(`^(?:[-*+]\s+|[0-9]+[.)]\s+|[0-9]+、)(.*)$`)

func coverageHeader(s string) bool {
	s = strings.ToLower(strings.TrimSpace(strings.Trim(s, "#* _")))
	s = strings.TrimSpace(strings.TrimRight(s, ":："))
	s = strings.TrimSpace(strings.Trim(s, "* _"))
	switch s {
	case "observed symptoms", "symptoms", "known bugs", "observed defects", "acceptance criteria", "acceptance requirements", "验收条件", "验收标准", "验收要求", "已知问题", "故障现象", "问题描述", "观察到的问题", "问题表现":
		return true
	}
	return false
}
func explicitCoverage(task string) ([]coverageCriterion, error) {
	var items []string
	var group []string
	active, fenced := false, false
	flush := func() {
		if len(group) > 0 {
			items = append(items, group...)
		}
		group = nil
		active = false
	}
	for _, line := range strings.Split(task, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			flush()
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		if coverageHeader(s) {
			flush()
			active = true
			continue
		}
		if !active {
			continue
		}
		if s == "" {
			continue
		}
		if m := coverageBullet.FindStringSubmatch(s); m != nil && strings.TrimSpace(m[1]) != "" {
			group = append(group, strings.TrimSpace(m[1]))
			continue
		}
		if len(group) > 0 && len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			group[len(group)-1] += "\n" + s
			continue
		}
		flush()
	}
	flush()
	if len(items) < 2 {
		return nil, nil
	}
	if len(items) > 24 {
		return nil, errors.New("explicit acceptance coverage exceeds 24 items; split the task")
	}
	var out []coverageCriterion
	for _, s := range items {
		if len(s) > 2048 {
			return nil, errors.New("explicit acceptance item exceeds 2048 bytes; split the task")
		}
		out = append(out, coverageCriterion{fmt.Sprintf("C%d", len(out)+1), s})
	}
	return out, nil
}
func coveragePrompt(criteria []coverageCriterion) string {
	if len(criteria) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nAcceptance coverage is required for every original item below. Keep separate checklist items; reproduce or reason about each defect, implement fixes, and run a meaningful final command covering ALL items after the last workspace change. Use actual test assertions, not print-only claims or syntax checks. The independent reviewer must map each item to actual command and supporting evidence. Missing coverage means continue, not success.")
	for _, c := range criteria {
		fmt.Fprintf(&b, "\n%s: %s", c.ID, c.Text)
	}
	return b.String()
}

// A final foreground command is necessary, not sufficient. Anything that
// might mutate state invalidates earlier proof; management tools do not.
func coverageAnchor(evidence []ToolEvidence) string {
	valid := ""
	for _, e := range evidence {
		if e.Tool == "run_command" || e.Tool == "shell" {
			valid = ""
			if e.Status == "finished" && e.JobID == "" && e.ExitCode != nil && *e.ExitCode == 0 {
				valid = e.ID
			}
			continue
		}
		if memoryMayChange(e.Tool) {
			valid = ""
		}
	}
	return valid
}
func validateCoverageVerdict(v reviewVerdict, criteria []coverageCriterion, evidence []ToolEvidence, anchor string) reviewVerdict {
	reject := func(reason string) reviewVerdict { return reviewVerdict{Verdict: "NEEDS_WORK", Reason: reason} }
	if len(v.Criteria) != len(criteria) {
		return reject("逐项验收缺失或条目数量不一致；必须逐项审查原始要求")
	}
	valid := map[string]bool{}
	for _, e := range evidence {
		if e.Status == "finished" && (e.ExitCode == nil || *e.ExitCode == 0) && e.Tool != "todowrite" && e.JobID == "" {
			valid[e.ID] = true
		}
	}
	expected := map[string]bool{}
	for _, c := range criteria {
		expected[c.ID] = true
	}
	all := true
	for _, row := range v.Criteria {
		if !expected[row.ID] || strings.TrimSpace(row.Reason) == "" || len(row.Reason) > 1024 || len(row.Evidence) > len(evidence) {
			return reject("逐项验收条目无效、重复或理由缺失")
		}
		delete(expected, row.ID)
		cited := false
		for _, id := range row.Evidence {
			if !valid[id] {
				return reject("逐项验收引用了不存在、失败或非执行证据")
			}
			if id == anchor {
				cited = true
			}
		}
		switch row.Status {
		case "COVERED":
			if !cited {
				return reject("逐项验收缺少最终实际成功命令的证据")
			}
		case "MISSING":
			all = false
		default:
			return reject("逐项验收状态无效")
		}
	}
	if v.Verdict == "PASS" && !all {
		v.Verdict = "NEEDS_WORK"
		v.Reason = "逐项验收存在未覆盖要求：" + v.Reason
	}
	return v
}

// Prose repair tasks with an explicit regression and preservation obligation
// merit a skeptical review even without a list of acceptance criteria. Keep
// this conservative; do not infer new immutable requirements from arbitrary prose.
func proseRepairReview(task string) bool {
	s := strings.ToLower(task)
	has := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(s, word) {
				return true
			}
		}
		return false
	}
	return has("fix", "repair", "bug", "defect", "修复", "缺陷", "故障") &&
		has("regression test", "regression suite", "regression check", "回归测试", "回归用例", "回归验证") &&
		has("preserve", "must not break", "must not regress", "backward compatib", "without breaking", "保持", "保留", "不能破坏", "不影响", "兼容")
}

const proseRepairPrompt = " For this repair, the original task explicitly requires regression testing and preservation of existing behavior. Before completion, test the reported failure and relevant neighboring cases (state transitions, boundary values, ordering, repeated operations, or negative cases when applicable). Demonstrate preservation with actual assertions or the existing suite. Passing the single supplied reproducer alone does not establish the full repair."
const proseRepairReviewer = " The user explicitly requires a regression repair that preserves existing behavior. Check the actual code/test evidence for the reported failure and relevant adjacent cases implied by the original task and implementation. Consider state transitions, ordering, repeated operations, or boundary conditions only when relevant. If the repair handles only one example but leaves an evident related case untested or incorrect, return NEEDS_WORK and explain the specific scenario. Do not invent requirements or demand irrelevant tests."
