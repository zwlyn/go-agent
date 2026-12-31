package settings

import "testing"

func TestRolloverSettingsRequireUserConfig(t *testing.T) {
	for _, id := range []string{"agent.rollover_mode", "agent.rollover_ratio", "agent.rollover_model_ratios"} {
		e, ok := Lookup(id)
		if !ok || e.Class != Guarded || e.Effect != Immediate {
			t.Fatalf("%s: expected guarded, immediate user configuration, got %+v", id, e)
		}
	}
}
