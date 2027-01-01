package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/state/sessionstore"
)

func TestMidTurnRolloverStopsAtCleanToolBoundary(t *testing.T) {
	// Build a large tool payload so one tool round crosses the threshold.
	blob := strings.Repeat("a", 12000)
	reg := tool.NewRegistry()
	reg.Add(fatTool{blob: blob})
	prov := &scriptedProvider{name: "p", turns: [][]provider.Chunk{
		{toolCallChunk("call_fat", "fat_read", "{}"), {Type: provider.ChunkDone}},
		{{Type: provider.ChunkText, Text: "should not be requested"}, {Type: provider.ChunkDone}},
	}}
	sess := sessionstore.NewSession("sys")
	a := New(prov, reg, sess, Options{ContextWindow: 4000, CompactRatio: 0.9, RolloverRatio: 0.5}, event.Discard)
	err := a.Run(context.Background(), "do work")
	if !errors.Is(err, ErrMidTurnRollover) {
		t.Fatalf("Run error = %v, want ErrMidTurnRollover", err)
	}
	if len(prov.requests) != 1 {
		t.Fatalf("provider requests = %d, want 1 (must stop before the next model call)", len(prov.requests))
	}
	msgs := sess.Snapshot()
	if len(msgs) < 2 {
		t.Fatalf("session too short: %+v", msgs)
	}
	last := msgs[len(msgs)-1]
	if last.Role != provider.RoleTool || last.ToolCallID != "call_fat" {
		t.Fatalf("last message = %+v, want paired tool result at boundary", last)
	}
	// Suppressing the check lets the same state continue in place.
	prov2 := &scriptedProvider{name: "p2", turns: [][]provider.Chunk{
		{{Type: provider.ChunkText, Text: "continued in place"}, {Type: provider.ChunkDone}},
	}}
	a2 := New(prov2, reg, sess, Options{ContextWindow: 4000, CompactRatio: 0.9, RolloverRatio: 0.5}, event.Discard)
	if err := a2.Run(WithMidTurnRolloverDisabled(context.Background()), "continue"); err != nil {
		t.Fatalf("disabled continuation: %v", err)
	}
	if len(prov2.requests) != 1 {
		t.Fatalf("disabled continuation requests = %d, want 1", len(prov2.requests))
	}
}
