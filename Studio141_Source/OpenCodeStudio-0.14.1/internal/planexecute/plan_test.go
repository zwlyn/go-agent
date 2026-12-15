package planexecute

import (
	"encoding/json"
	"testing"
)

func TestOrderedPlanTransitions(t *testing.T) {
	s := New()
	if e := s.Apply([]Item{{"read", "pending"}, {"write", "pending"}}); e != nil {
		t.Fatal(e)
	}
	if s.Phase != Executing || s.FirstStep() != "read" || s.Items()[0].Status != "in_progress" {
		t.Fatal(s)
	}
	for _, items := range [][]Item{
		{{"read", "completed"}, {"write", "pending"}},
		{{"write", "completed"}, {"read", "pending"}},
		{{"read", "in_progress"}, {"write", "completed"}},
	} {
		if s.Clone().Apply(items) == nil {
			t.Fatal("invalid transition", items)
		}
	}
	s.Observe("e1")
	if e := s.Apply([]Item{{"read", "completed"}, {"write", "pending"}}); e != nil {
		t.Fatal(e)
	}
	if s.Phase != Replanning || s.Executed[0].Evidence[0] != "e1" {
		t.Fatal(s)
	}
	for _, items := range [][]Item{
		{{"write", "pending"}},
		{{"read", "completed"}},
		{{"read", "completed"}, {"write", "completed"}},
		{{"read", "completed"}, {"read", "pending"}},
	} {
		if s.Clone().Apply(items) == nil {
			t.Fatal("invalid replan", items)
		}
	}
	if e := s.Apply([]Item{{"read", "completed"}, {"write and validate", "pending"}}); e != nil {
		t.Fatal(e)
	}
	if s.FirstStep() != "write and validate" || len(s.Evidence) != 0 {
		t.Fatal(s)
	}
	s.Observe("e2")
	if e := s.Apply([]Item{{"read", "completed"}, {"write and validate", "completed"}}); e != nil {
		t.Fatal(e)
	}
	if e := s.Apply(s.Items()); e != nil || s.Phase != Final {
		t.Fatal(e, s)
	}
	b, e := json.Marshal(s)
	if e != nil {
		t.Fatal(e)
	}
	var restored State
	if e = json.Unmarshal(b, &restored); e != nil || restored.Phase != Final || len(restored.Executed) != 2 {
		t.Fatal(e, restored)
	}
	clone := s.Clone()
	clone.Executed[0].Evidence[0] = "changed"
	if s.Executed[0].Evidence[0] != "e1" {
		t.Fatal("clone shares evidence")
	}
	if e = s.Apply([]Item{{"read", "completed"}, {"write and validate", "completed"}, {"fix", "pending"}}); e != nil || s.FirstStep() != "fix" {
		t.Fatal(e, s)
	}
}

func TestFastAdvanceAndFailureReplan(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail bool
		want string
	}{{"no_change", false, Executing}, {"failure_requires_review", true, Replanning}} {
		t.Run(tc.name, func(t *testing.T) {
			s := New()
			if e := s.Apply([]Item{{"read", "pending"}, {"write", "pending"}}); e != nil {
				t.Fatal(e)
			}
			s.Observe("read-success")
			if tc.fail {
				s.ObserveFailure("real-failure")
			}
			if e := s.Apply([]Item{{"read", "completed"}, {"write", "in_progress"}}); e != nil {
				t.Fatal(e)
			}
			if s.Phase != tc.want || len(s.Executed) != 1 || len(s.Evidence) != 0 || s.FirstStep() != "write" {
				t.Fatal(s)
			}
			if (s.FastAdvances == 1) == tc.fail {
				t.Fatal("incorrect fast advance", s)
			}
		})
	}
	s := New()
	if e := s.Apply([]Item{{"old path", "pending"}, {"write", "pending"}}); e != nil {
		t.Fatal(e)
	}
	cancel := []Item{{"old path", "cancelled"}, {"write", "pending"}}
	if s.Clone().Apply(cancel) == nil {
		t.Fatal("cancel accepted without evidence")
	}
	s.ObserveFailure("missing-path")
	if e := s.Apply(cancel); e != nil || s.Phase != Replanning || len(s.Executed) != 0 || len(s.Aborted) != 1 {
		t.Fatal(e, s)
	}
	if s.Clone().Apply([]Item{}) == nil {
		t.Fatal("replanner dropped all unfinished work")
	}
	if e := s.Apply([]Item{{"new path", "pending"}, {"write", "pending"}}); e != nil || s.FirstStep() != "new path" {
		t.Fatal(e, s)
	}
	if s.Clone().Apply([]Item{{"new path", "completed"}, {"write", "pending"}}) == nil {
		t.Fatal("old evidence reused")
	}
	if s.Aborted[0].Evidence[0] != "missing-path" {
		t.Fatal("missing audit evidence")
	}
	clone := s.Clone()
	clone.Aborted[0].Evidence[0] = "fake"
	if s.Aborted[0].Evidence[0] != "missing-path" {
		t.Fatal("clone alias")
	}
}
