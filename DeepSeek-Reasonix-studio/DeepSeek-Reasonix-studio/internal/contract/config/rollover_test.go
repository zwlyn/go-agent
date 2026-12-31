package config

import (
	"testing"

	"github.com/BurntSushi/toml"
)

func TestRolloverPolicy(t *testing.T) {
	cfg := Default()
	mode, ratio := cfg.RolloverPolicy("local/qwen")
	if mode != "suggest" || ratio != 0.60 {
		t.Fatalf("default policy: %s %v", mode, ratio)
	}
	cfg.Agent.RolloverMode = "auto"
	cfg.Agent.RolloverRatio = 0.55
	cfg.Agent.RolloverModelRatios = map[string]float64{"deepseek/chat": 0.80}
	mode, ratio = cfg.RolloverPolicy("deepseek/chat")
	if mode != "auto" || ratio != 0.80 {
		t.Fatalf("model override: %s %v", mode, ratio)
	}
	mode, ratio = cfg.RolloverPolicy("local/qwen")
	if mode != "auto" || ratio != 0.55 {
		t.Fatalf("global policy: %s %v", mode, ratio)
	}
	cfg.Agent.RolloverMode = "invalid"
	mode, _ = cfg.RolloverPolicy("local/qwen")
	if mode != "off" {
		t.Fatal("invalid mode must not enable automatic rollover")
	}
}

func TestRolloverPolicySurvivesConfigRendering(t *testing.T) {
	cfg := Default()
	cfg.Agent.RolloverMode = "auto"
	cfg.Agent.RolloverRatio = 0.60
	cfg.Agent.RolloverModelRatios = map[string]float64{"deepseek/chat": 0.80}
	for _, body := range []string{RenderTOMLForScope(cfg, RenderScopeFull), RenderTOMLProjectDelta(cfg)} {
		loaded := Default()
		if _, err := toml.Decode(body, loaded); err != nil {
			t.Fatal(err)
		}
		if mode, ratio := loaded.RolloverPolicy("deepseek/chat"); mode != "auto" || ratio != 0.80 {
			t.Fatalf("mode/ratio lost in rendering: %s %v", mode, ratio)
		}
	}
}
