package cli

import (
	"testing"

	"reasonix/internal/contract/config"
	"reasonix/internal/session/control"
)

func TestHeadlessRolloverPolicyFallbacksSafely(t *testing.T) {
	dir := t.TempDir()
	ctrl := control.New(control.Options{SessionDir: dir, Label: "headless"})
	defer ctrl.Close()
	cfg := &config.Config{}
	cfg.Agent.RolloverMode = "suggest"
	if got := rolloverHeadlessResume(ctrl, nil, cfg, "/s/original.jsonl"); got != "/s/original.jsonl" {
		t.Fatalf("disabled policy changed session path: %q", got)
	}
	cfg.Agent.RolloverMode = "auto"
	cfg.Agent.RolloverRatio = 0.60
	// An unavailable rollover (no executor/session here) must not break the
	// resumable path; the original session keeps running.
	if got := rolloverHeadlessResume(ctrl, nil, cfg, "/s/original.jsonl"); got != "/s/original.jsonl" {
		t.Fatalf("failed rollover changed session path: %q", got)
	}
	if got := rolloverHeadlessResume(ctrl, nil, cfg, ""); got != "" {
		t.Fatalf("fresh headless run should not rollover: %q", got)
	}
}
