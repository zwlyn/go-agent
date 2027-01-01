package agent

import (
	"testing"

	"reasonix/internal/contract/provider"
	"reasonix/internal/state/sessionstore"
)

func TestLatestAssistantAnswerAfterIgnoresInheritedForkHistory(t *testing.T) {
	sess := sessionstore.NewSession("sys")
	sess.Add(provider.Message{Role: provider.RoleAssistant, Content: "PARENT-ANSWER"})
	if got := latestAssistantAnswerAfter(sess, sess.Len()); got != "" {
		t.Fatalf("inherited answer leaked into child answer: %q", got)
	}
	start := sess.Len()
	sess.Add(provider.Message{Role: provider.RoleAssistant, Content: "CHILD-ANSWER"})
	if got := latestAssistantAnswerAfter(sess, start); got != "CHILD-ANSWER" {
		t.Fatalf("child answer = %q, want CHILD-ANSWER", got)
	}
}
