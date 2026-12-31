package boot

import (
	"fmt"
	"strings"
	"testing"

	"reasonix/internal/contract/provider"
	"reasonix/internal/state/sessionstore"
)

// Verify the original constraint actually crosses the model request boundary
// after ten physical session changes, without copying the previous handoffs.
func TestEffectRolloverTenWindows(t *testing.T) {
	testEffectRolloverWindows(t, 10)
}

func TestEffectRolloverThirtyTwoWindows(t *testing.T) {
	testEffectRolloverWindows(t, 32)
}

func testEffectRolloverWindows(t *testing.T, rollovers int) {
	t.Helper()
	// Each window count registers its own recording provider kind; the
	// process-wide registry rejects a duplicate registration.
	kind := fmt.Sprintf("context-rollover-effect-%d", rollovers)
	h := newProjectionHarness(t, kind, "", "\ncontext_window = 131072\n")
	h.ctrl.EnsureSessionPath()
	const rootConstraint = "库存协议要求 ALPHA-481：必须匹配已签订协议"
	const finalRequest = "FINAL_QUERY：请确认库存协议要求"
	h.turn(rootConstraint)
	rootID := sessionstore.BranchID(h.ctrl.SessionPath())
	for i := 2; i <= rollovers+1; i++ {
		path, err := h.ctrl.Rollover()
		if err != nil {
			t.Fatalf("segment %d rollover: %v", i, err)
		}
		child, err := sessionstore.LoadSession(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(child.Messages) != 1 || !child.Messages[0].HostAuthored {
			t.Fatalf("segment %d copied previous transcript: %d messages", i, len(child.Messages))
		}
		meta, ok, err := sessionstore.LoadBranchMeta(path)
		if err != nil || !ok || meta.Continuation == nil || meta.Continuation.RootID != rootID || meta.Continuation.Sequence != i {
			t.Fatalf("segment %d metadata: %+v (%v)", i, meta, err)
		}
		if err := h.ctrl.Resume(child, path); err != nil {
			t.Fatal(err)
		}
		if i < rollovers+1 {
			h.turn(fmt.Sprintf("工作阶段 %d：处理报表格式", i))
		}
	}
	req := h.turn(finalRequest)
	var text strings.Builder
	for _, m := range req.Messages {
		if m.Role != provider.RoleSystem {
			text.WriteString(m.Content)
		}
	}
	body := text.String()
	if !strings.Contains(body, "<continuation-context>") || !strings.Contains(body, rootID) || !strings.Contains(body, rootConstraint) {
		projection := projectionOf(t, req, finalRequest)
		start := strings.Index(projection, "<continuation-context>")
		if start >= 0 {
			projection = projection[start:]
		} else {
			projection = "no continuation block in actual turn"
		}
		t.Fatalf("original constraint missing at model boundary: %.3000s", projection)
	}
	if strings.Count(body, finalRequest) != 1 {
		t.Fatal("the current user request was duplicated or lost")
	}
	if strings.Count(body, "Host continuity handoff (segment") != 1 {
		t.Fatal("recursive handoffs reached the model")
	}
}
