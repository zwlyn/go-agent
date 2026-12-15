package repomap

import (
	"context"
	"fmt"
	"reflect"
	"testing"
)

func TestCompoundLexical133(t *testing.T) {
	for _, name := range []string{"SettleInvoice", "settle_invoice", "HTTPClient", "http-client"} {
		if !compoundMatch(name, map[string]bool{"settle": true, "invoice": true, "http": true, "client": true}) {
			t.Fatal(name)
		}
	}
	if compoundMatch("SettleInvoice", map[string]bool{"invoice": true}) {
		t.Fatal("partial match")
	}
	if !reflect.DeepEqual(identifierParts("HTTPClient"), []string{"http", "client"}) {
		t.Fatal(identifierParts("HTTPClient"))
	}
	var files []File
	for i := 0; i < 40; i++ {
		files = append(files, Extract(fmt.Sprintf("a%02d.go", i), fmt.Sprintf("package p\nfunc Caller%d(){ Unrelated() }", i)))
	}
	files = append(files, Extract("z.go", "package p\nfunc Unrelated(){}"), Extract("b.go", "package p\nfunc SettleInvoice(){}"))
	h, e := Rank(context.Background(), files, "settle invoice", 5)
	if e != nil || h[0].Name != "SettleInvoice" {
		t.Fatal(h, e)
	}
	h, e = Rank(context.Background(), files, "Unrelated settle invoice", 5)
	if e != nil || h[0].Name != "Unrelated" {
		t.Fatal("exact priority", h, e)
	}
}
