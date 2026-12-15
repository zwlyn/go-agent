package repomap

import (
	"context"
	"fmt"
	"reflect"
	"testing"
)

func TestHybrid134(t *testing.T) {
	// A generic exact hit disables old compound fallback. Many popular generic
	// definitions are plausible graph candidates but not the requested operation.
	files := []File{Extract("billing/settle_invoice.go", "package billing\nfunc SettleInvoice(){}"), Extract("billing/types.go", "package billing\ntype Invoice struct{}")}
	for i := 0; i < 30; i++ {
		files = append(files, Extract(fmt.Sprintf("common/a%02d.go", i), fmt.Sprintf("package common\nfunc Common%d(){ Invoice(); Common%d() }", i, (i+1)%30)))
	}
	ctx := context.Background()
	query := "settle invoice"
	old, _ := Rank(ctx, files, query, 3)
	next, e := HybridRank(ctx, files, query, 3)
	if e != nil {
		t.Fatal(e)
	}
	has := func(h []Hit, name string) bool {
		for _, x := range h {
			if x.Name == name {
				return true
			}
		}
		return false
	}
	t.Logf("graph=%v hybrid=%v", old, next)
	if !has(next, "SettleInvoice") || next[0].Name != "SettleInvoice" {
		t.Fatal(next)
	}
	for i, j := 0, len(files)-1; i < j; i, j = i+1, j-1 {
		files[i], files[j] = files[j], files[i]
	}
	again, e := HybridRank(ctx, files, query, 3)
	if e != nil || !reflect.DeepEqual(next, again) {
		t.Fatal(again, e)
	}
	exact, e := HybridRank(ctx, files, "SettleInvoice", 1)
	if e != nil || len(exact) != 1 || exact[0].Name != "SettleInvoice" {
		t.Fatal(exact, e)
	}
	graph, _ := Rank(ctx, files, "no_such_term", 5)
	fallback, e := HybridRank(ctx, files, "no_such_term", 5)
	if e != nil || !reflect.DeepEqual(graph, fallback) {
		t.Fatal(fallback, e)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := HybridRank(cancelled, files, query, 3); e == nil {
		t.Fatal("cancel ignored")
	}
}

func TestImpact134(t *testing.T) {
	files := []File{Extract("service.go", "package p\nfunc SettleInvoice(){}"), Extract("service_test.go", "package p\nfunc TestSettle(){ SettleInvoice(); SettleInvoice() }"), Extract("other.go", "package p\nfunc Other(){ SettleInvoice() }\n// Unrelated()"), Extract("fake.go", "package p\n// SettleInvoice\nfunc Unrelated(){ _ = \"SettleInvoice\" }"), Extract("external.py", "def SettleInvoice():\n pass")}
	h, n, e := Impact(context.Background(), files, "SettleInvoice", 10)
	if e != nil || n != 2 || len(h) != 4 {
		t.Fatal(h, n, e)
	}
	got := map[string]int{}
	for _, x := range h {
		got[x.Path] = x.References
	}
	if got["service_test.go"] != 2 || got["other.go"] != 1 {
		t.Fatal(got)
	}
	if !h[0].Approx || h[0].Path != "external.py" {
		t.Fatal(h)
	}
	_, n, e = Impact(context.Background(), files, "settleInvoice", 10)
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, e := Impact(ctx, files, "SettleInvoice", 10); e == nil {
		t.Fatal("cancel ignored")
	}
}

// Fixed synthetic retrieval corpus, independent expected target per query.
// This measures ranking, not LLM task success.
func TestHybridRankingSuite134(t *testing.T) {
	cases := []struct{ ext, query, target, source, generic, genericSource, distractor string }{
		{"go", "settle invoice", "SettleInvoice", "package billing\nfunc SettleInvoice() {}", "Invoice", "package billing\ntype Invoice struct{}", "package common\nfunc Noise%d(){Invoice();Noise%d()}"},
		{"java", "calculate rebate", "calculateRebate", "public class Fees {\n public int calculateRebate() {return 0;}\n}", "Rebate", "public class Rebate {}", "public class Noise%d {\n public void noise(){ Rebate x; Noise%d y; }\n}"},
		{"py", "normalize hospital", "normalize_hospital", "def normalize_hospital():\n pass", "hospital", "def hospital():\n pass", "def noise%d():\n hospital(); noise%d()"},
		{"ts", "refresh cache", "refreshCache", "export function refreshCache() {}", "cache", "export function cache() {}", "function noise%d(){cache();noise%d()}"},
		{"js", "build report", "buildReport", "function buildReport() {}", "report", "function report() {}", "function noise%d(){report();noise%d()}"},
		{"rs", "load config", "load_config", "fn load_config() {}", "config", "fn config() {}", "fn noise%d(){config();noise%d();}"},
	}
	var graphRR, hybridRR float64
	graphTop1, hybridTop1, graphTop3, hybridTop3 := 0, 0, 0, 0
	for _, tc := range cases {
		t.Run(tc.ext, func(t *testing.T) {
			files := []File{Extract("business/target."+tc.ext, tc.source), Extract("business/generic."+tc.ext, tc.genericSource)}
			for i := 0; i < 24; i++ {
				files = append(files, Extract(fmt.Sprintf("common/noise%02d.%s", i, tc.ext), fmt.Sprintf(tc.distractor, i, (i+1)%24)))
			}
			g, e := Rank(context.Background(), files, tc.query, 10)
			if e != nil {
				t.Fatal(e)
			}
			h, e := HybridRank(context.Background(), files, tc.query, 10)
			if e != nil {
				t.Fatal(e)
			}
			rank := func(h []Hit) int {
				for i, x := range h {
					if x.Name == tc.target && x.Path == "business/target."+tc.ext {
						return i + 1
					}
				}
				return 0
			}
			a, b := rank(g), rank(h)
			t.Logf("query=%q graph_rank=%d hybrid_rank=%d", tc.query, a, b)
			if a > 0 {
				graphRR += 1 / float64(a)
			}
			if b > 0 {
				hybridRR += 1 / float64(b)
			}
			if a == 1 {
				graphTop1++
			}
			if b == 1 {
				hybridTop1++
			}
			if a > 0 && a <= 3 {
				graphTop3++
			}
			if b > 0 && b <= 3 {
				hybridTop3++
			}
			if b == 0 || b > 3 {
				t.Fatalf("target not in top 3: %v", h)
			}
		})
	}
	t.Logf("ranking_summary count=%d graph_top1=%d hybrid_top1=%d graph_top3=%d hybrid_top3=%d graph_mrr10=%.6f hybrid_mrr10=%.6f", len(cases), graphTop1, hybridTop1, graphTop3, hybridTop3, graphRR/float64(len(cases)), hybridRR/float64(len(cases)))
}
