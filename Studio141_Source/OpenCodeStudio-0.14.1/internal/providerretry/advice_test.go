package providerretry

import (
	"net/http"
	"testing"
	"time"
)

func TestAdviceHTTPDateAndBudget(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, value   string
		elapsed, want time.Duration
		ok            bool
	}{
		{"date", now.Add(10 * time.Second).Format(http.TimeFormat), 8 * time.Second, 2 * time.Second, true},
		{"date expired", now.Add(-time.Second).Format(http.TimeFormat), 0, time.Second, true},
		{"date too long", now.Add(61 * time.Second).Format(http.TimeFormat), 20 * time.Second, 0, false},
		{"numeric boundary", "60", 0, 60 * time.Second, true},
		{"negative invalid", "-2", 0, time.Second, true},
		{"invalid suffix", "4garbage", 0, time.Second, true},
		{"huge number", "99999999999999999999999999999999999999999999999999999999999", 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := Capture(http.Header{"Retry-After": {tc.value}}, now)
			d, ok := a.Delay(503, 0, now.Add(tc.elapsed))
			if ok != tc.ok || d != tc.want {
				t.Fatalf("delay=%v retry=%v want %v %v", d, ok, tc.want, tc.ok)
			}
		})
	}
}
func TestAdviceNeverExpandsRetryPolicy(t *testing.T) {
	now := time.Now()
	a := Capture(http.Header{"X-Should-Retry": {"true"}}, now)
	for _, status := range []int{200, 400, 401, 403, 404, 409, 413, 422} {
		if _, ok := a.Delay(status, 0, now); ok {
			t.Fatal(status)
		}
	}
	for i := 0; i < 3; i++ {
		if d, ok := a.Delay(503, i, now); !ok || d != time.Duration(1<<i)*time.Second {
			t.Fatal(i, d, ok)
		}
	}
	if _, ok := a.Delay(503, 3, now); ok {
		t.Fatal("retry ceiling")
	}
}
