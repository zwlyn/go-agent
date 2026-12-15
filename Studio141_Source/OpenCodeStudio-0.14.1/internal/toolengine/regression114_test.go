package toolengine

import (
	"context"
	"strings"
	"testing"
)

func TestHandlerPanicIsUnknown114(t *testing.T) {
	n := 0
	r, e := NewRegistry([]Entry[int, int]{{Definition: def("write"), Run: func(context.Context, int, Call) Result[int] { n++; panic("private detail") }}})
	if e != nil {
		t.Fatal(e)
	}
	s, e := NewSnapshot(r.Definitions(Selection{}))
	if e != nil {
		t.Fatal(e)
	}
	v := r.Execute(context.Background(), 0, Call{Name: "write", Arguments: `{"value":"x"}`}, "ask", &s, nil)
	if n != 1 || v.Status != Interrupted || !strings.Contains(v.Text, "unknown") || strings.Contains(v.Text, "private detail") {
		t.Fatal(n, v)
	}
}
