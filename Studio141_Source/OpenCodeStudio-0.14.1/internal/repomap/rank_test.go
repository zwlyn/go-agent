package repomap

import (
	"context"
	"fmt"
	"reflect"
	"testing"
)

func TestRankDefinitions(t *testing.T) {
	var files []File
	for i := 0; i < 180; i++ {
		files = append(files, Extract(fmt.Sprintf("a%03d.go", i), fmt.Sprintf("package x\nfunc Caller%d(){ SettleInvoice() }\n// func Fake()\n", i)))
	}
	files = append(files, Extract("z_invoice.go", "package x\n\nfunc SettleInvoice() {}\n"))
	hits, e := Rank(context.Background(), files, "修复SettleInvoice函数", 10)
	if e != nil || len(hits) != 10 || hits[0].Path != "z_invoice.go" || hits[0].Line != 3 || hits[0].Name != "SettleInvoice" || hits[0].Approx {
		t.Fatal(hits, e)
	}
	for _, h := range hits {
		if h.Name == "Fake" {
			t.Fatal(h)
		}
	}
	for i, j := 0, len(files)-1; i < j; i, j = i+1, j-1 {
		files[i], files[j] = files[j], files[i]
	}
	again, e := Rank(context.Background(), files, "修复SettleInvoice函数", 10)
	if e != nil || !reflect.DeepEqual(hits, again) {
		t.Fatal("nondeterministic", again, e)
	}
}
func TestApproxAndCancel(t *testing.T) {
	java := Extract("Invoice.java", "public class Invoice {\n public void settle() {}\n}\n")
	py := Extract("invoice.py", "def settle_invoice():\n pass\n")
	if !java.Approx || len(java.Defs) != 2 || java.Defs[1].Name != "settle" || !py.Approx || len(py.Defs) != 1 {
		t.Fatal(java, py)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := Rank(ctx, []File{java}, "Invoice", 5); e == nil {
		t.Fatal("cancel ignored")
	}
}
func TestReferenceGraphWithoutExactQuery(t *testing.T) {
	files := []File{Extract("a.go", "package p\nfunc A(){ BusinessLogic(); BusinessLogic() }"), Extract("b.go", "package p\nfunc B(){ BusinessLogic() }"), Extract("c.go", "package p\nfunc BusinessLogic(){}"), Extract("d.go", "package p\nfunc Unrelated(){}")}
	h, e := Rank(context.Background(), files, "", 4)
	if e != nil || len(h) != 4 || h[0].Name != "BusinessLogic" {
		t.Fatal(h, e)
	}
}
