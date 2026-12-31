package main

import (
	"context"
	"testing"
)

// The offline provider is intentionally unable to answer from memory: each
// probe succeeds only when the model-visible request after rollover actually
// contains the planted fact. This guards the benchmark harness end to end.
func TestOfflineRolloverBenchmarkHarness(t *testing.T) {
	rep, err := runBenchmark(context.Background(), offlineProvider{}, "offline", options{
		Segments: 3, FillerBytes: 2000, Model: "offline-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total != 3 || rep.Hits != 3 {
		t.Fatalf("hits = %d/%d, probes=%+v", rep.Hits, rep.Total, rep.Probes)
	}
	for _, p := range rep.Probes {
		if !p.OK || p.Answer != p.Expected {
			t.Fatalf("probe failed: %+v", p)
		}
	}
}
