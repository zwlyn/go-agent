package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRepoMapImpactAdapter134(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	for p, s := range map[string]string{"service.go": "package p\nfunc Alpha(){}", "service_test.go": "package p\nfunc TestAlpha(){Alpha()}", "unrelated.go": "package p\nfunc Other(){}", "alt.py": "def Alpha():\n pass"} {
		if e := os.WriteFile(filepath.Join(root, p), []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	out, e := repoMapStrategy(ctx, root, ".", "Alpha", 10, repositoryTags, "impact")
	if e != nil || !strings.Contains(out, "multiple definitions") || !strings.Contains(out, "service_test.go refs=1") || strings.Contains(out, "unrelated.go") || !strings.Contains(out, "alt.py refs=0 def:1 [approx]") {
		t.Fatal(out, e)
	}
	out, e = repoMapStrategy(ctx, root, ".", "Alpha", 1, repositoryTags, "impact")
	if e != nil || !strings.Contains(out, "candidate limit reached") {
		t.Fatal(out, e)
	}
	if e = os.Remove(filepath.Join(root, "alt.py")); e != nil {
		t.Fatal(e)
	}
	out, e = repoMapStrategy(ctx, root, ".", "Alpha", 10, repositoryTags, "impact")
	if e != nil || strings.Contains(out, "alt.py") || strings.Contains(out, "multiple definitions") {
		t.Fatal(out, e)
	}
	for _, q := range []struct{ path, query, strategy string }{{"../", "Alpha", "impact"}, {".", "Alpha Other", "impact"}, {".", "Alpha", "invalid"}} {
		if _, e := repoMapStrategy(ctx, root, q.path, q.query, 10, repositoryTags, q.strategy); e == nil {
			t.Fatal("accepted invalid", q)
		}
	}
}

// Deterministic local HTTP model adapter uses only the real tool response to
// generate the report. The fixture oracle is separate and never reads the model's final text.
func TestRepoMapImpactHarness134(t *testing.T) {
	var calls atomic.Int32
	var tokens atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Messages []ChatMessage
			Tools    []map[string]any
		}
		if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
			http.Error(w, "bad", 400)
			return
		}
		n := int(calls.Add(1))
		tokens.Add(int64(estimateRequestWithTools(q.Messages, q.Tools)))
		id := fmt.Sprintf("impact-%d", n)
		last := ""
		for i := len(q.Messages) - 1; i >= 0; i-- {
			if q.Messages[i].Role == "tool" {
				last = q.Messages[i].Content
				break
			}
		}
		switch n {
		case 1:
			answer(w, "", testCall(id, "repo_map", `{"query":"settle invoice","strategy":"hybrid","limit":3}`))
		case 2:
			if !strings.Contains(last, "service.go:2 SettleInvoice") {
				answer(w, "target not found")
				return
			}
			answer(w, "", testCall(id, "repo_map", `{"query":"SettleInvoice","strategy":"impact","limit":12}`))
		case 3:
			if !strings.Contains(last, "Impact candidates for SettleInvoice") {
				answer(w, "impact result missing")
				return
			}
			var paths []string
			for _, line := range strings.Split(last, "\n") {
				if i := strings.Index(line, " refs="); i > 0 {
					paths = append(paths, line[:i])
				}
			}
			sort.Strings(paths)
			a, _ := json.Marshal(map[string]string{"path": "impact.txt", "content": strings.Join(paths, "\n") + "\n"})
			answer(w, "", testCall(id, "write_file", string(a)))
		case 4:
			answer(w, "", testCall(id, "todowrite", `{"todos":[{"content":"identify change candidates","status":"completed"}]}`))
		default:
			answer(w, "Candidate list generated; not type-resolved.")
		}
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	root := s.Location.Directory
	fixtures := map[string]string{"service.go": "package p\nfunc SettleInvoice(){}\ntype Invoice struct{}", "job.go": "package p\nfunc Job(){SettleInvoice()}", "service_test.go": "package p\nfunc TestInvoice(){SettleInvoice()}", "noise.go": "package p\nfunc Noise(){}\n// SettleInvoice"}
	for p, v := range fixtures {
		if e = os.WriteFile(filepath.Join(root, p), []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	request(t, c, "POST", base+"/runtime", map[string]any{"mode": "auto", "maxRounds": 10}, 200)
	const expected = "job.go\nservice.go\nservice_test.go\n"
	contract, _ := json.Marshal(map[string]any{"checks": []map[string]string{{"kind": "file_equals", "path": "impact.txt", "content": expected}, {"kind": "unchanged", "path": "service.go"}}})
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "TASK_CONTRACT_V1\n" + string(contract) + "\nEND_TASK_CONTRACT\nFind the settle invoice function and output the candidate change impact files."}, 200)
	runFinished(t, c, s.ID)
	got, e := os.ReadFile(filepath.Join(root, "impact.txt"))
	if e != nil || string(got) != expected || c.sessions[s.ID].LastState != "succeeded" || calls.Load() != 5 {
		t.Fatalf("got=%q err=%v state=%s calls=%d", got, e, c.sessions[s.ID].LastState, calls.Load())
	}
	for p, v := range fixtures {
		b, e := os.ReadFile(filepath.Join(root, p))
		if e != nil || string(b) != v {
			t.Fatal("fixture modified", p, e)
		}
	}
	t.Logf("impact_harness requests=%d input_estimate=%d independent_artifact=pass", calls.Load(), tokens.Load())
}

func BenchmarkRepoMapHybrid134(b *testing.B) {
	root := b.TempDir()
	for i := 0; i < 180; i++ {
		var s strings.Builder
		s.WriteString("package p\n")
		for j := 0; j < 80; j++ {
			fmt.Fprintf(&s, "func Noise%d_%d(){ Invoice(); Noise%d_%d() }\n", i, j, i, (j+1)%80)
		}
		if e := os.WriteFile(filepath.Join(root, fmt.Sprintf("noise%03d.go", i)), []byte(s.String()), 0600); e != nil {
			b.Fatal(e)
		}
	}
	if e := os.WriteFile(filepath.Join(root, "target.go"), []byte("package p\nfunc SettleInvoice(){}\ntype Invoice struct{}"), 0600); e != nil {
		b.Fatal(e)
	}
	for _, strategy := range []string{"graph", "hybrid", "impact"} {
		b.Run(strategy, func(b *testing.B) {
			query := "settle invoice"
			if strategy == "impact" {
				query = "Invoice"
			}
			if _, e := repoMapStrategy(context.Background(), root, ".", query, 10, repositoryTags, strategy); e != nil {
				b.Fatal(e)
			}
			b.ResetTimer()
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, e := repoMapStrategy(context.Background(), root, ".", query, 10, repositoryTags, strategy); e != nil {
					b.Fatal(e)
				}
			}
		})
	}
}
