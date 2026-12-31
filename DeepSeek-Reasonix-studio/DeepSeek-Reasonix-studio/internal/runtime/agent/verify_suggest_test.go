package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/base/testenv"
	"reasonix/internal/runtime/completion"
	"reasonix/internal/state/instruction"
)

func TestInferTargetedChecksFromGoWorkspace(t *testing.T) {
	root := testenv.TempDir(t)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "pkg", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := inferTargetedChecks([]completion.Change{{Path: "pkg/api/handler.go"}, {Path: "pkg/api/service.go"}}, root,
		[]instruction.VerifyCheck{{Command: "go vet ./..."}})
	if len(got) != 1 || got[0] != "go test ./pkg/api -count=1" {
		t.Fatalf("targeted checks = %q", got)
	}
}

func TestInferTargetedChecksForPythonWithoutPytestFallsBackToCompile(t *testing.T) {
	root := testenv.TempDir(t)
	got := inferTargetedChecks([]completion.Change{{Path: "scripts/tool.py"}}, root, nil)
	if len(got) != 1 || got[0] != "python -m py_compile scripts/tool.py" {
		t.Fatalf("targeted checks = %q", got)
	}
	got = inferTargetedChecks([]completion.Change{{Path: "scripts/tool.py"}}, root, nil)
	if strings.Contains(strings.Join(got, " "), "pytest") {
		t.Fatalf("unexpected pytest without config: %q", got)
	}
}

func TestVerificationNudgeMessageNamesInferredCheck(t *testing.T) {
	root := testenv.TempDir(t)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &Agent{agentConfig: agentConfig{writeWorkspaceRoot: root}, verifyNudge: true}
	msg := a.verificationNudgeMessage("workspace files changed", completion.Report{Changes: []completion.Change{{Path: "main.go"}}})
	if !strings.Contains(msg, "go test . -count=1") {
		t.Fatalf("nudge message missing inferred check:\n%s", msg)
	}
}
