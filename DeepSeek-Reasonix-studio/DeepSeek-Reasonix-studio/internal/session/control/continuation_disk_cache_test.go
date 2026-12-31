package control

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/contract/provider"
)

func TestContinuationDiskCacheCodecRoundTripAndCorruption(t *testing.T) {
	want := &continuationLineageCache{
		Key: "chain-key\x00root", Root: "root-id",
		Complete: true, BudgetLimited: true, IncompleteReason: "partial",
		Segments: []continuationCachedSegment{{
			ID: "seg-2", Path: "/tmp/seg-2.jsonl", Segment: 2,
			TranscriptSig: continuationFileSig{Size: 12345, ModNano: 987654321},
			MetaSig:       continuationFileSig{Size: 77, ModNano: 123456789},
			Messages: []continuationCachedMessage{
				{Role: provider.RoleUser, Index: 0, Body: "用户原文\nline two"},
				{Role: provider.RoleTool, Name: "bash", Index: 2, Body: "output\x00with\xffbytes"},
			},
		}},
	}
	data, ok := encodeContinuationDiskLineage(want, continuationDiskCacheMaxBytes)
	if !ok {
		t.Fatal("encode failed")
	}
	got, ok := decodeContinuationDiskLineage(data, want.Key)
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch: ok=%v got=%+v", ok, got)
	}
	if _, ok := decodeContinuationDiskLineage(data, "another-key"); ok {
		t.Fatal("mismatched cache key decoded")
	}
	for name, corrupt := range map[string][]byte{
		"empty":     nil,
		"truncated": data[:len(data)-1],
		"trailing":  append(append([]byte(nil), data...), 0),
		"flipped": func() []byte {
			c := append([]byte(nil), data...)
			c[len(c)-1] ^= 0xff
			return c
		}(),
	} {
		if _, ok := decodeContinuationDiskLineage(corrupt, want.Key); ok {
			t.Fatalf("%s payload decoded", name)
		}
	}
	badVersion := append([]byte(nil), data...)
	badVersion[len(continuationDiskCacheMagic)]++
	if _, ok := decodeContinuationDiskLineage(badVersion, want.Key); ok {
		t.Fatal("wrong cache version decoded")
	}

	small, ok := encodeContinuationDiskLineage(want, 32)
	if ok || small != nil {
		t.Fatalf("oversized payload should be rejected: %d bytes ok=%v", len(small), ok)
	}
	// A body just below the limit still encodes; the limit is checked before
	// writing, so integer overflow-sized string lengths cannot sneak through.
	near := &continuationLineageCache{Key: "k", Root: "r", Segments: []continuationCachedSegment{{
		ID: "s", Path: "p", Messages: []continuationCachedMessage{{Body: strings.Repeat("x", 64)}},
	}}}
	if data, ok := encodeContinuationDiskLineage(near, 256); !ok || bytes.Contains(data, []byte("overflow")) {
		t.Fatalf("small payload rejected: ok=%v len=%d", ok, len(data))
	}
}
