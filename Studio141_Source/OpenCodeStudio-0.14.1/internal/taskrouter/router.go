// Package taskrouter selects a strategy without model calls or execution authority.
package taskrouter

import "strings"

type Decision struct {
	Mode   string `json:"mode"`
	Reason string `json:"reason"`
}

// Only an explicit planning-and-execution instruction selects the more costly
// planner. Ambiguous tasks retain goal mode, not an unverified normal run.
func Choose(text string, readOnly, contract bool, rounds int) Decision {
	q := strings.ToLower(strings.TrimSpace(text))
	if contract && readOnly {
		return Decision{"goal", "explicit acceptance contract requires goal permission"}
	}
	if readOnly {
		return Decision{"normal", "read-only permission"}
	}
	if !contract {
		switch q {
		case "hi", "hello", "你好", "谢谢", "thanks", "thank you":
			return Decision{"normal", "standalone greeting"}
		}
	}
	if rounds >= 8 {
		for _, s := range []string{"plan and execute", "plan-execute-replan", "先规划再执行", "先制定计划再执行", "分阶段规划执行", "先制定计划，然后执行"} {
			if strings.Contains(q, s) {
				return Decision{"planned", "explicit multi-stage execution request"}
			}
		}
	}
	if contract {
		return Decision{"goal", "explicit acceptance contract"}
	}
	return Decision{"goal", "default evidence-based execution"}
}
