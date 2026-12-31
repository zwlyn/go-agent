package control

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"reasonix/internal/contract/provider"
	"reasonix/internal/state/sessionstore"
)

// This synthetic fixture measures whether evidence reaches the request, not
// whether a live model understands it. Each saved session has an independently
// verifiable digest and the same workspace/model; no summaries are copied.
func seedContinuationMatrix(t *testing.T, c *Controller, segments int, filler string) []string {
	t.Helper()
	var paths []string
	var parent, root, digest string
	for i := 1; i <= segments+1; i++ {
		s := sessionstore.NewSession("synthetic recall matrix")
		if i <= segments {
			s.Add(provider.Message{Role: provider.RoleUser, Content: fmt.Sprintf("Business field SCOPE_%03d is assigned VALUE_%03d_Z9. Preserve this exact mapping.", i, i)})
			if filler != "" {
				s.Add(provider.Message{Role: provider.RoleUser, Content: filler})
			}
			s.Add(provider.Message{Role: provider.RoleAssistant, Content: "Recorded."})
		} else {
			s.Add(provider.Message{Role: provider.RoleUser, HostAuthored: true, Content: "Host continuity handoff: synthetic matrix"})
		}
		path := sessionstore.NewSessionPath(c.SessionDir(), "recall-matrix")
		if err := s.Save(path); err != nil {
			t.Fatal(err)
		}
		id := sessionstore.BranchID(path)
		if i == 1 {
			root = id
		}
		if err := sessionstore.UpdateBranchMeta(path, false, func(m *sessionstore.BranchMeta) error {
			m.Name = "Recall matrix"
			m.Model = c.ModelRef()
			m.WorkspaceRoot = c.WorkspaceRoot()
			m.ParentID = parent
			if i > 1 {
				m.Continuation = &sessionstore.ContinuationMeta{
					RootID: root, RootTitle: "Recall matrix", Sequence: i,
					ParentDigest: digest, ParentProviderFingerprint: c.RuntimeSelection().ProviderFingerprint,
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		_, state, intact, err := sessionstore.LoadSessionDisplayMessages(path)
		if err != nil || !intact {
			t.Fatalf("source identity: %v, intact=%v", err, intact)
		}
		digest, parent = state.DigestHex, id
		paths = append(paths, path)
	}
	last := paths[len(paths)-1]
	session, err := sessionstore.LoadSession(last)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(session, last); err != nil {
		t.Fatal(err)
	}
	return paths
}

func TestContinuationRecallQualityMatrix(t *testing.T) {
	for _, tc := range []struct {
		name string
		segments int
		filler string
		probes []int
	}{
		{name: "40-segments", segments: 40, probes: []int{1, 6, 17, 32, 40}},
		{name: "wide-history", segments: 12, filler: strings.Repeat("unrelated filler paragraph. ", 18000), probes: []int{1, 2, 6, 12}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, _ := runTwoTurns(t)
			c.modelRef = "matrix-model"
			seedContinuationMatrix(t, c, tc.segments, tc.filler)
			hits := 0
			for _, n := range tc.probes {
				query := fmt.Sprintf("SCOPE_%03d", n)
				start := time.Now()
				got := c.continuationRecall(query)
				elapsed := time.Since(start)
				needle := fmt.Sprintf("VALUE_%03d_Z9", n)
				ok := strings.Contains(got, needle)
				if ok {
					hits++
				}
				t.Logf("RECALL_MATRIX case=%s query=%s hit=%t bytes=%d elapsed_ms=%d", tc.name, query, ok, len(got), elapsed.Milliseconds())
				if !ok {
					t.Errorf("missed original mapping for %s after %d segments", query, tc.segments)
				}
				if len(got) > continuationRecallBytes {
					t.Errorf("recall exceeded hard injection budget: %d", len(got))
				}
			}
			t.Logf("RECALL_MATRIX case=%s hits=%d total=%d", tc.name, hits, len(tc.probes))
		})
	}
}
