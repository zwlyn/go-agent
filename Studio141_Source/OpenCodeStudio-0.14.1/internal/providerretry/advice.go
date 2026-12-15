// Package providerretry adapts mature provider retry mechanisms to the Studio
// transport boundary. No tool execution, model protocol, or Core dependency.
//
// Adapted from Pi packages/ai/src/utils/provider-retry.ts (MIT, Copyright (c)
// 2026 Earendil Inc.) and Codex codex-rs/http-client/src/retry_after.rs
// (Apache-2.0). Modified for Go, the existing Studio transient-status allowlist,
// bounded waits, strict numeric parsing and no replay of partial responses.
// See third_party/pi/LICENSE.txt and third_party/codex/LICENSE.txt.
package providerretry

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxDelay = 60 * time.Second

// Advice captures the original server deadline at receipt, following Codex's
// RetryAfter. Transferring the error through layers never restarts the wait.
type Advice struct {
	deadline  time.Time
	excessive bool
	veto      bool
}

// numericDelay ports Pi's millisecond/fractional-second handling but accepts
// only nonnegative decimal syntax. Oversized values are recognized, not ignored.
func numericDelay(value string, unit time.Duration) (d time.Duration, valid, excessive bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false, false
	}
	dots, digits := 0, 0
	for _, c := range value {
		if c == '.' {
			dots++
		} else if c >= '0' && c <= '9' {
			digits++
		} else {
			return 0, false, false
		}
	}
	if dots > 1 || digits == 0 {
		return 0, false, false
	}
	v, err := strconv.ParseFloat(value, 64)
	if math.IsInf(v, 1) || v > float64(maxDelay)/float64(unit) {
		return 0, true, true
	}
	if err != nil || math.IsNaN(v) || v < 0 {
		return 0, false, false
	}
	return time.Duration(math.Ceil(v * float64(unit))), true, false
}

// Capture ports Pi's header priority and maximum wait and Codex's absolute
// deadline. HTTP-date parsing uses the standard library's three HTTP formats.
// The timestamp should be sampled before reading the error response body.
func Capture(h http.Header, receivedAt time.Time) Advice {
	a := Advice{veto: strings.EqualFold(strings.TrimSpace(h.Get("X-Should-Retry")), "false")}
	for _, f := range []struct {
		name string
		unit time.Duration
	}{{"Retry-After-Ms", time.Millisecond}, {"Retry-After", time.Second}} {
		value := h.Get(f.name)
		d, ok, large := numericDelay(value, f.unit)
		if !ok && f.name == "Retry-After" {
			if date, err := http.ParseTime(strings.TrimSpace(value)); err == nil {
				d = max(0, date.Sub(receivedAt))
				ok = true
				large = d > maxDelay
			}
		}
		if ok {
			a.excessive = large
			if !large {
				a.deadline = receivedAt.Add(d)
			}
			break
		}
	}
	return a
}

// Delay retains Studio's explicit status allowlist and exponential floor; a
// server may veto a retry but may not force retry of an unsafe status. The
// caller must separately exclude overflow, partial streams and cancellation.
func (a Advice) Delay(status, attempt int, now time.Time) (time.Duration, bool) {
	if a.veto || a.excessive || attempt < 0 || attempt >= 3 {
		return 0, false
	}
	switch status {
	case 408, 429, 500, 502, 503, 504:
	default:
		return 0, false
	}
	d := time.Duration(1<<attempt) * time.Second
	if !a.deadline.IsZero() {
		d = max(d, a.deadline.Sub(now))
	}
	if d > maxDelay {
		return 0, false
	}
	return d, true
}
