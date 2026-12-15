package runcontrol

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestGuardWindowAndCancellation(t *testing.T) {
	var g ReadLoopGuard
	obs := []Observation{{Tool: "read", Args: "{}", Result: "same"}}
	for i := 1; i <= 5; i++ {
		if g.Record(obs, true) != i {
			t.Fatal(i)
		}
	}
	for i := 0; i < 10; i++ {
		g.Record(nil, false)
	}
	if g.Record(obs, true) != 1 {
		t.Fatal("window")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wait, guard := StartModelWait(ctx, time.Second, time.Second)
	defer guard.Close()
	MarkModelProgress(wait)
	cancel()
	<-wait.Done()
	if !errors.Is(context.Cause(wait), context.Canceled) {
		t.Fatal(context.Cause(wait))
	}
}

func Test119FailureScopeAndBoundedHint(t *testing.T) {
	x := NewExecution(false)
	x.ObserveScoped("run_command", "failed", "bad", true, "cmdA", "command A", false)
	x.ObserveScoped("run_command", "finished", "good", true, "cmdB", "command B", true)
	if x.Assess("done", nil, "").Ready {
		t.Fatal("unrelated success cleared failure")
	}
	x.ObserveScoped("run_command", "finished", "launched", true, "cmdA", "command A", false)
	if x.Assess("done", nil, "").Ready {
		t.Fatal("unverified launch cleared failure")
	}
	x.ObserveScoped("run_command", "finished", "fixed", true, "cmdA", "command A", true)
	if !x.Assess("done", nil, "").Ready {
		t.Fatal("same invocation success did not clear failure")
	}
	for i := 0; i < 12; i++ {
		k := fmt.Sprint(i)
		x.ObserveScoped("run_command", "failed", k, true, k, k, false)
	}
	if !strings.Contains(x.FailureHint(), "4 additional unresolved failures") || x.Assess("done", nil, "").Ready {
		t.Fatal(x.FailureHint())
	}
}
