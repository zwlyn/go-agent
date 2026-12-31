package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// RolloverPolicy is a desktop continuity policy; it never changes a model's
// physical context limit or the runtime's emergency compaction threshold.
func (c *Config) RolloverPolicy(model string) (mode string, ratio float64) {
	if c == nil {
		return "off", 0
	}
	mode = strings.ToLower(strings.TrimSpace(c.Agent.RolloverMode))
	switch mode {
	case "", "suggest":
		mode = "suggest"
	case "auto", "off":
	default:
		mode = "off"
	}
	ratio = c.Agent.RolloverRatio
	if !validRolloverRatio(ratio) {
		ratio = 0.60
	}
	if override := c.Agent.RolloverModelRatios[model]; validRolloverRatio(override) {
		ratio = override
	}
	return mode, ratio
}

func validRolloverRatio(ratio float64) bool { return ratio > 0.10 && ratio < 0.95 }

func renderRolloverSettings(buf *strings.Builder, c, d *Config) bool {
	wrote := false
	if c.Agent.RolloverMode != d.Agent.RolloverMode {
		fmt.Fprintf(buf, "rollover_mode = %q\n", c.Agent.RolloverMode)
		wrote = true
	}
	if c.Agent.RolloverRatio != d.Agent.RolloverRatio {
		fmt.Fprintf(buf, "rollover_ratio = %s\n", formatFloat(c.Agent.RolloverRatio))
		wrote = true
	}
	if !maps.Equal(c.Agent.RolloverModelRatios, d.Agent.RolloverModelRatios) {
		var entries []string
		for _, key := range slices.Sorted(maps.Keys(c.Agent.RolloverModelRatios)) {
			entries = append(entries, fmt.Sprintf("%q = %s", key, formatFloat(c.Agent.RolloverModelRatios[key])))
		}
		fmt.Fprintf(buf, "rollover_model_ratios = {%s}\n", strings.Join(entries, ", "))
		wrote = true
	}
	return wrote
}
