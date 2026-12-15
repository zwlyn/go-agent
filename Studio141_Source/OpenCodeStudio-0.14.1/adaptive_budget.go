package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	sessionstore "opencode-studio/internal/session"
)

// Calibrate the existing estimator against the actual provider input, including
// cache hits. Use only successful text-only turns. Unlike Pi's direct last-usage
// anchor, Studio reconstructs a different projection/tool catalog each turn;
// a conservative correction of that projection avoids assuming a fixed prefix.
func calibrationScope(m Model) string {
	b, _ := json.Marshal([]string{m.ID, m.BaseURL, m.Model, m.providerKind(), m.wireProtocol(), m.ReasoningEffort, m.VisionMode})
	d := sha256.Sum256(b)
	return hex.EncodeToString(d[:])
}
func updateCalibration(old sessionstore.TokenCalibration, m Model, h []ChatMessage, tools []map[string]any, u Usage) sessionstore.TokenCalibration {
	if u.Prompt <= 0 || u.Prompt > 1<<30 {
		return old
	}
	for _, v := range h {
		if len(v.Images) > 0 || len(v.PDFs) > 0 {
			return old
		}
	}
	estimated := estimateRequestWithTools(h, tools)
	if estimated < 512 {
		return old
	}
	scope := calibrationScope(m)
	if old.Scope != scope {
		old = sessionstore.TokenCalibration{Scope: scope, Factor: 1000}
	}
	old.Samples = min(old.Samples+1, 1000000)
	old.LastEstimate = estimated
	old.LastMeasured = u.Prompt
	// Do not expand the configured physical context on optimistic usage reports.
	// Once underestimation is observed keep the high-water correction, plus 5%.
	if u.Prompt > estimated {
		ratio := int((int64(u.Prompt)*1050 + int64(estimated) - 1) / int64(estimated))
		old.Factor = max(1000, old.Factor, ratio)
	}
	return old
}
func calibratedLimit(m Model, c sessionstore.TokenCalibration) (limit, reserve, factor int) {
	limit = m.Context
	if limit <= 0 {
		limit = 32768
	}
	reserve = outputReserve(limit, m.MaxOutput)
	factor = 1000
	if c.Scope == calibrationScope(m) && c.Factor > 1000 {
		factor = c.Factor
	}
	if limit > reserve && factor > 1000 {
		limit = reserve + int(int64(limit-reserve)*1000/int64(factor))
	}
	return
}

// Legacy session JSON omits the optional calibration until a valid sample exists.
func sessionCalibration(s *Session) sessionstore.TokenCalibration {
	if s != nil && s.Calibration != nil {
		return *s.Calibration
	}
	return sessionstore.TokenCalibration{}
}
