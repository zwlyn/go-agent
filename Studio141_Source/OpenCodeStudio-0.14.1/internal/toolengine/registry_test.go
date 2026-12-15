package toolengine

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func def(name string) map[string]any {
	return map[string]any{"type": "function", "function": map[string]any{"name": name, "parameters": map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"type": "string"}}, "required": []string{"value"}, "additionalProperties": false}}}
}
func TestRegistryDuplicateMissingAndImmutable(t *testing.T) {
	d := def("read")
	h := func(context.Context, int, Call) Result[int] { return Result[int]{Status: Finished, Value: 1} }
	entry := Entry[int, int]{Definition: d, Policy: Policy{ReadOnly: true}, Run: h}
	if _, e := NewRegistry([]Entry[int, int]{entry, entry}); e == nil {
		t.Fatal("duplicate accepted")
	}
	if _, e := NewRegistry([]Entry[int, int]{{Definition: d}}); e == nil {
		t.Fatal("missing handler accepted")
	}
	unsafe := entry
	unsafe.Policy = Policy{ReadOnly: true, Child: true, Network: true}
	if _, e := NewRegistry([]Entry[int, int]{unsafe}); e == nil {
		t.Fatal("unsafe child network policy accepted")
	}
	unsafe.Policy = Policy{ReadOnly: true, WorkspaceWrite: true}
	if _, e := NewRegistry([]Entry[int, int]{unsafe}); e == nil {
		t.Fatal("contradictory write policy accepted")
	}
	r, e := NewRegistry([]Entry[int, int]{entry})
	if e != nil {
		t.Fatal(e)
	}
	d["function"].(map[string]any)["name"] = "evil"
	out := r.Definitions(Selection{Mode: "read_only"})
	snap, e := NewSnapshot(out)
	if e != nil {
		t.Fatal(e)
	}
	out[0]["function"].(map[string]any)["parameters"].(map[string]any)["required"] = nil
	if snap.Validate(Call{Name: "read", Arguments: `{}`}) == nil {
		t.Fatal("snapshot mutated")
	}
	if Name(r.Definitions(Selection{})[0]) != "read" {
		t.Fatal("registry mutated")
	}
	if _, e := NewSnapshot([]map[string]any{def("x"), def("x")}); e == nil {
		t.Fatal("duplicate advertised tool accepted")
	}
}
func TestRegistryGateMiddlewareAndDynamic(t *testing.T) {
	var order []string
	wrap := func(name string) Middleware[int, int] {
		return func(next Handler[int, int]) Handler[int, int] {
			return func(ctx context.Context, s int, c Call) Result[int] {
				order = append(order, name+" before")
				r := next(ctx, s, c)
				order = append(order, name+" after")
				return r
			}
		}
	}
	h := func(_ context.Context, s int, _ Call) Result[int] {
		order = append(order, "execute")
		return Result[int]{Text: "ERROR: ordinary file contents", Status: Finished, Value: s}
	}
	r, e := NewRegistry([]Entry[int, int]{{Definition: def("write"), Run: h}}, wrap("a"), wrap("b"))
	if e != nil {
		t.Fatal(e)
	}
	snap, e := NewSnapshot([]map[string]any{def("write"), def("remote")})
	if e != nil {
		t.Fatal(e)
	}
	var resolved int
	resolver := func(name string) (Handler[int, int], Policy, bool) { resolved++; return h, Policy{}, name == "remote" }
	for _, tc := range []struct {
		c    Call
		mode string
	}{{Call{Name: "write", Arguments: `{}`}, "full_access"}, {Call{Name: "write", Arguments: `{"value":"x"}`}, "read_only"}, {Call{Name: "hidden", Arguments: `{"value":"x"}`}, "full_access"}} {
		v := r.Execute(context.Background(), 1, tc.c, tc.mode, &snap, resolver)
		if v.Status != Failed || len(order) != 0 || resolved != 0 {
			t.Fatalf("guard did not precede middleware: %+v %v %d", v, order, resolved)
		}
	}
	if v := r.Execute(context.Background(), 1, Call{Name: "remote", Arguments: `{"value":"x"}`}, "full_access", nil, resolver); v.Status != Failed || resolved != 0 || len(order) != 0 {
		t.Fatal("missing snapshot bypassed guards", v)
	}
	if v := r.ExecuteTrusted(context.Background(), 1, Call{Name: "remote", Arguments: `{"value":"x"}`}, "full_access"); v.Status != Failed || resolved != 0 {
		t.Fatal("trusted adapter resolved external tool", v)
	}
	v := r.Execute(context.Background(), 42, Call{Name: "remote", Arguments: `{"value":"x"}`}, "full_access", &snap, resolver)
	if v.Status != Finished || v.Value != 42 || resolved != 1 || strings.Join(order, ",") != "a before,b before,execute,b after,a after" {
		t.Fatalf("%+v %v %d", v, order, resolved)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v = r.Execute(ctx, 1, Call{Name: "remote", Arguments: `{"value":"x"}`}, "full_access", &snap, resolver)
	if v.Status != Interrupted || resolved != 1 {
		t.Fatal(v, resolved)
	}
}
func TestRegistryConcurrentCalls(t *testing.T) {
	var calls atomic.Int32
	h := func(context.Context, int, Call) Result[int] { calls.Add(1); return Result[int]{Status: Finished} }
	r, e := NewRegistry([]Entry[int, int]{{Definition: def("read"), Run: h, Policy: Policy{ReadOnly: true}}})
	if e != nil {
		t.Fatal(e)
	}
	snap, e := NewSnapshot(r.Definitions(Selection{}))
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := r.Execute(context.Background(), 0, Call{Name: "read", Arguments: `{"value":"x"}`}, "read_only", &snap, nil)
			if v.Status != Finished {
				t.Error(v)
			}
			d := r.Definitions(Selection{})
			d[0]["type"] = "changed"
		}()
	}
	wg.Wait()
	if calls.Load() != 32 {
		t.Fatal(calls.Load())
	}
}
