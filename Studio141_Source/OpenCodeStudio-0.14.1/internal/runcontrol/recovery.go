package runcontrol

import (
	"crypto/sha256"
	"encoding/json"
	"sort"
)

// PreflightGuard tracks exact executor-confirmed rejections independently of
// successful read/checklist actions in a mixed batch. Never use for a launched
// command, unknown outcome, or permission denial. A possible side effect or
// user steering resets the observation window; no automatic retries occur.
type PreflightGuard struct{ recent []map[[32]byte]bool }

const PreflightWarn = 2
const PreflightStop = 4
const preflightWindow = 6

func (g *PreflightGuard) Record(rejections []Observation, barrier bool) int {
	if barrier {
		g.recent = nil
		return 0
	}
	current := make(map[[32]byte]bool)
	for _, ob := range rejections {
		raw, _ := json.Marshal(ob)
		current[sha256.Sum256(raw)] = true
	}
	g.recent = append(g.recent, current)
	if len(g.recent) > preflightWindow {
		g.recent = g.recent[len(g.recent)-preflightWindow:]
	}
	maxCount := 0
	for sig := range current {
		count := 0
		for _, step := range g.recent {
			if step[sig] {
				count++
			}
		}
		if count > maxCount {
			maxCount = count
		}
	}
	return maxCount
}

// A fresh evidence ID is not progress unless an actual acceptance check
// changes status. Stable checklist ordering also prevents superficial reorder
// from resetting the bounded completion continuation budget.
func stableCompletionState(todo []ChecklistItem, checks []AcceptanceCheck) ([]ChecklistItem, []AcceptanceCheck) {
	ts := append([]ChecklistItem(nil), todo...)
	sort.Slice(ts, func(i, j int) bool {
		if ts[i].Content == ts[j].Content {
			return ts[i].Status < ts[j].Status
		}
		return ts[i].Content < ts[j].Content
	})
	cs := append([]AcceptanceCheck(nil), checks...)
	for i := range cs {
		cs[i].EvidenceID = ""
	}
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].Label == cs[j].Label {
			return !cs[i].Passed && cs[j].Passed
		}
		return cs[i].Label < cs[j].Label
	})
	return ts, cs
}
