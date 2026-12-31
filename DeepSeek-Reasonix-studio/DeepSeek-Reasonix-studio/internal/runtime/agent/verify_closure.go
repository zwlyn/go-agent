package agent

import (
	"context"
	"fmt"
	"strings"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/runtime/completion"
	"reasonix/internal/safety/evidence"
)

// emitCompletionSummary publishes the content-free end-of-turn quality record
// derived from the evidence ledger. It is emitted once per Run (including
// failed/paused runs) so frontends and headless metrics can tell a verified
// finish from a turn that changed files without any passing check.
func (a *Agent) emitCompletionSummary(runErr error) {
	if a == nil || !a.verifyNudge || a.task.ledger == nil {
		return
	}
	rep := completion.Build(nil, a.task.ledger, a.pathInWorkspace)
	info := &event.CompletionSummaryInfo{
		Preset:    a.AgentPreset(),
		Mutations: rep.Mutations,
		Review:    "none",
	}
	for _, v := range rep.Verifications {
		if v.Inconclusive || v.Stale {
			continue
		}
		if v.Passed {
			info.ChecksPassed++
		} else {
			info.ChecksFailed++
		}
	}
	seen := map[string]bool{}
	for _, g := range rep.Gaps {
		kind := g.Kind.String()
		if seen[kind] {
			continue
		}
		seen[kind] = true
		info.GapKinds = append(info.GapKinds, kind)
	}
	switch {
	case runErr != nil:
		info.Verdict = "blocked"
	case len(rep.Gaps) > 0:
		info.Verdict = "partial"
	default:
		info.Verdict = "complete"
	}
	a.svc.sink.Emit(event.Event{Kind: event.CompletionSummary, Completion: info})
}

// verificationNudgeGap returns the most actionable verification gap in rep, or
// "" when the turn owes no verification reminder.
func verificationNudgeGap(rep completion.Report) string {
	for _, g := range rep.Gaps {
		switch g.Kind {
		case completion.GapUnbackedClaim:
			return "a claimed verification has no matching passing run: " + g.Detail
		case completion.GapFailedVerification:
			return "the last verification failed: " + g.Detail
		case completion.GapStaleVerification:
			return "the last passing verification predates the latest change: " + g.Detail
		case completion.GapInconclusiveVerification:
			return "the last verification did not yield a readable verdict: " + g.Detail
		case completion.GapUnverifiedChange:
			return "workspace files changed this turn and no passing verification has run since the latest change"
		}
	}
	return ""
}

// verificationNudgeMessage is the single bounded host reminder given before a
// final answer is accepted. It stays short and names the project-declared
// checks when there are any.
func (a *Agent) verificationNudgeMessage(gap string, rep completion.Report) string {
	var b strings.Builder
	b.WriteString("Host verification check before finishing: ")
	b.WriteString(gap)
	b.WriteString(".")
	if len(rep.Changes) > 0 {
		var paths []string
		for _, ch := range rep.Changes {
			if len(paths) == 3 {
				break
			}
			paths = append(paths, ch.Path)
		}
		b.WriteString(" Changed: ")
		b.WriteString(strings.Join(paths, ", "))
		if len(rep.Changes) > len(paths) {
			fmt.Fprintf(&b, " (+%d more)", len(rep.Changes)-len(paths))
		}
		b.WriteString(".")
	}
	if len(a.projectChecks) > 0 {
		var cmds []string
		for _, ck := range a.projectChecks {
			if len(cmds) == 3 {
				break
			}
			if cmd := strings.TrimSpace(ck.Command); cmd != "" {
				cmds = append(cmds, cmd)
			}
		}
		if len(cmds) > 0 {
			b.WriteString(" Project checks: ")
			b.WriteString(strings.Join(cmds, " ; "))
			b.WriteString(".")
		}
	}
	if targeted := a.targetedChecks(rep.Changes); len(targeted) > 0 {
		b.WriteString(" Suggested targeted checks: ")
		b.WriteString(strings.Join(targeted, " ; "))
		b.WriteString(".")
	}
	b.WriteString(" Do not claim completion yet: run the smallest relevant verification now and fix any failure, or if verification truly cannot run here, say plainly what remains unverified.")
	return b.String()
}

// maybeNudgeVerification gives the model at most one bounded reminder per turn
// when files changed and the ledger has no fresh passing verification. It
// returns true when a reminder was injected (the caller should continue the
// tool loop instead of accepting the final answer).
func (a *Agent) maybeNudgeVerification(state *turnRuntime) bool {
	if a == nil || !a.verifyNudge || state == nil || state.verifyNudged || a.task.ledger == nil {
		return false
	}
	rep := completion.Build(nil, a.task.ledger, a.pathInWorkspace)
	gap := verificationNudgeGap(rep)
	if gap == "" {
		return false
	}
	state.verifyNudged = true
	a.svc.sink.Emit(event.Event{Kind: event.Notice, Level: event.LevelInfo, Code: event.NoticeCodeEvidenceNudge,
		Text: "verification is still missing; asking the model to verify before finishing", Detail: gap})
	a.sess.conversation.Add(provider.Message{
		Role: provider.RoleUser, HostAuthored: true,
		Content: a.withTurnPreferences(a.verificationNudgeMessage(gap, rep)),
	})
	return true
}

// postEditDiagnosticsText appends bounded language-server diagnostics to the
// result of a successful mutating call, when the host wired a provider.
func (a *Agent) postEditDiagnosticsText(ctx context.Context, rec evidence.Receipt) string {
	if a == nil || a.svc.postEditDiagnostics == nil || !rec.Success || !(rec.Mutation || rec.Write) {
		return ""
	}
	paths := append(append([]string(nil), rec.Paths...), rec.Created...)
	if len(paths) == 0 {
		return ""
	}
	return strings.TrimSpace(a.svc.postEditDiagnostics(ctx, paths))
}
