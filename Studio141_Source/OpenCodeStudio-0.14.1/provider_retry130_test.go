package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Test the public provider error boundary, rather than the private parser.
func Test130ProviderRetryAdvice(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		headers  map[string]string
		allowed  bool
		min, max time.Duration
	}{
		{"server veto", 503, map[string]string{"X-Should-Retry": "false"}, false, 0, 0},
		{"millisecond priority", 429, map[string]string{"Retry-After-Ms": "2500", "Retry-After": "30"}, true, 2400 * time.Millisecond, 2600 * time.Millisecond},
		{"fractional seconds", 429, map[string]string{"Retry-After": "2.5"}, true, 2400 * time.Millisecond, 2600 * time.Millisecond},
		{"over budget ms", 503, map[string]string{"Retry-After-Ms": "61000"}, false, 0, 0},
		{"overflow seconds", 429, map[string]string{"Retry-After": "999999999999999999999999999999999"}, false, 0, 0},
		{"invalid ms falls back", 429, map[string]string{"Retry-After-Ms": "NaN", "Retry-After": "3"}, true, 2900 * time.Millisecond, 3100 * time.Millisecond},
		{"auth override forbidden", 401, map[string]string{"X-Should-Retry": "true"}, false, 0, 0},
		{"bad request override forbidden", 400, map[string]string{"X-Should-Retry": "true"}, false, 0, 0},
		{"ordinary transient", 503, nil, true, time.Second, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest("POST", "http://localhost/v1/responses", nil)
			r := &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":{"message":"fixture"}}`)), Request: req}
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			e := providerError(r, "")
			delay, ok := retryDelay(e, 0, time.Now())
			if ok != tc.allowed || (ok && (delay < tc.min || delay > tc.max)) {
				t.Fatalf("retry=%v delay=%v want retry=%v range=[%v,%v]", ok, delay, tc.allowed, tc.min, tc.max)
			}
		})
	}
}

func Test130RetryDeadlineDoesNotRestart(t *testing.T) {
	req, _ := http.NewRequest("POST", "http://localhost/v1/responses", nil)
	r := &http.Response{StatusCode: 429, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("rate limit")), Request: req}
	r.Header.Set("Retry-After", "10")
	e := providerError(r, "")
	d, ok := retryDelay(e, 0, time.Now().Add(8*time.Second))
	if !ok || d < 1900*time.Millisecond || d > 2100*time.Millisecond {
		t.Fatalf("retry=%v remaining=%v want ~2s", ok, d)
	}
}

// Drive all three real request encoders through a local HTTP server. No actual
// remote model or side-effecting tool is called; the second response is fatal.
func Test130RetryAcrossProtocols(t *testing.T) {
	for _, protocol := range []string{protocolChat, protocolResponses, protocolMessages} {
		for _, veto := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/veto=%v", protocol, veto), func(t *testing.T) {
				var calls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if calls.Add(1) == 1 {
						if veto {
							w.Header().Set("X-Should-Retry", "false")
						}
						w.Header().Set("Retry-After-Ms", "5")
						w.WriteHeader(503)
					} else {
						w.WriteHeader(401)
					}
					_, _ = io.WriteString(w, `{"error":{"message":"fixture"}}`)
				}))
				defer srv.Close()
				var scheduled int
				m := Model{BaseURL: srv.URL, Model: "fixture", Protocol: protocol}
				_, _, err := requestModelTurn(context.Background(), m, "", []ChatMessage{{Role: "user", Content: "test"}}, nil, nil, func(int, time.Duration) { scheduled++ })
				want := int32(2)
				if veto {
					want = 1
				}
				if err == nil || calls.Load() != want || scheduled != int(want-1) {
					t.Fatalf("calls=%d scheduled=%d err=%v want calls=%d", calls.Load(), scheduled, err, want)
				}
			})
		}
	}
}
