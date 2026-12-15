package runcontrol

import "testing"

func Test128PreflightWindow(t *testing.T) {
	a := Observation{Tool: "write_file", Args: `{"content":"bad"}`, Result: "missing path"}
	b := Observation{Tool: "write_file", Args: `{"content":"other"}`, Result: "missing path"}
	var g PreflightGuard
	for i := 1; i <= 4; i++ {
		if n := g.Record([]Observation{a, a}, false); n != i {
			t.Fatalf("duplicates counted within round: %d != %d", n, i)
		}
	}
	if g.Record([]Observation{b}, false) != 1 {
		t.Fatal("different arguments should be separate")
	}
	if g.Record([]Observation{a}, true) != 0 || g.Record([]Observation{a}, false) != 1 {
		t.Fatal("barrier did not reset")
	}
	for i := 0; i < 6; i++ {
		g.Record(nil, false)
	}
	if g.Record([]Observation{a}, false) != 1 {
		t.Fatal("window did not expire")
	}
}
func Test128StableCompletion(t *testing.T) {
	x := NewExecution(true)
	x.Observe("read_file", "finished", "read", false)
	for i := 0; i < 3; i++ {
		todo := []ChecklistItem{{"first", "completed"}, {"second", "completed"}}
		if i%2 != 0 {
			todo[0], todo[1] = todo[1], todo[0]
		}
		x.SetAcceptance([]AcceptanceCheck{{Label: "command", Passed: true, EvidenceID: string(rune('a' + i))}, {Label: "file", Passed: false}})
		d := x.Assess("done", todo, "")
		if d.Ready || (d.Hint != "") != (i < 2) {
			t.Fatalf("iteration %d: %#v", i, d)
		}
	}
	// A new passed check must still permit completion, even after stagnation.
	x.SetAcceptance([]AcceptanceCheck{{Label: "command", Passed: true, EvidenceID: "new"}, {Label: "file", Passed: true}})
	if !x.Assess("done", []ChecklistItem{{"first", "completed"}, {"second", "completed"}}, "").Ready {
		t.Fatal("actual progress ignored")
	}
}
