package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/contract/provider"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/safety/evidence"
	"reasonix/internal/state/sessionstore"
)

const rolloverHandoffBytes = 16 * 1024

// Rollover saves a bounded, host-authored handoff in a new conversation.
// Opening the returned path is a separate operation owned by the frontend.
func (c *Controller) Rollover() (string, error) {
	return c.rollover(0)
}

func (c *Controller) RolloverIfDue(ratio float64) (string, error) {
	if !(ratio > 0.10 && ratio < 0.95) {
		return "", nil
	}
	return c.rollover(ratio)
}

// RolloverThreshold uses the actual provider-visible input window and the
// existing emergency compaction boundary, not the canonical log size.
func RolloverThreshold(window, compactAt int, ratio float64) int {
	if window <= 0 || !(ratio > 0.10 && ratio < 0.95) {
		return 0
	}
	at := int(float64(window) * ratio)
	if compactAt > 0 {
		at = min(at, compactAt)
	}
	return max(1, at)
}

func (c *Controller) rollover(ratio float64) (string, error) {
	if c.executor == nil || c.sessionDir == "" || c.SessionPath() == "" {
		return "", fmt.Errorf("%w: no persisted conversation", ErrBranchUnavailable)
	}
	if err := c.ensureWriteAuthorityReady(); err != nil {
		return "", err
	}
	if err := c.beginRotation(); err != nil {
		if errors.Is(err, errTurnRunningRotation) || errors.Is(err, errRotationInProgress) {
			return "", ErrTurnRunning
		}
		return "", err
	}
	defer c.endRotation()
	if ratio > 0 {
		at := RolloverThreshold(c.executor.ContextWindow(), c.executor.CompactTrigger(), ratio)
		if at == 0 {
			return "", nil
		}
		usage := c.executor.ContextBreakdown()
		if at-usage.System-usage.Tools < min(8192, usage.Window/10) {
			return "", nil
		}
		report := c.executor.ContextReport()
		folded := report.LastSource >= at && (report.LastMode == agent.CompactionModeArchived || report.LastMode == agent.CompactionModeSummarized)
		if usage.Total < at && !folded {
			return "", nil
		}
	}
	source := c.SessionPath()
	if c.CompositionBinding() != nil || c.Goal() != "" {
		return "", fmt.Errorf("%w: rollover requires an ordinary conversation without a bound goal", ErrBranchUnavailable)
	}
	if c.PendingPrompt() || c.hasUnfinishedSessionJobs(source) {
		return "", ErrTurnRunning
	}
	inboxStore, err := c.ensureInbox()
	if err != nil {
		return "", err
	}
	inbox := inboxStore.Snapshot()
	if inbox.Unrecovered || len(inbox.Items) != 0 {
		return "", fmt.Errorf("%w: resolve the session inbox before rollover", ErrBranchUnavailable)
	}
	c.flushRecoveryPersistence(source)
	if err := c.Snapshot(); err != nil {
		return "", err
	}
	if c.SessionPath() != source {
		return "", ErrBranchStale
	}
	msgs := c.executor.Session().Snapshot()
	preview, turns := sessionstore.SessionPreviewFromMessages(msgs)
	if turns == 0 {
		return "", fmt.Errorf("%w: no authored turns to continue", ErrBranchUnavailable)
	}
	// Older/CLI snapshots can lack a workspace sidecar. The active source
	// just saved under this controller is the only such session we may bind;
	// never relabel a source already assigned to a different workspace.
	var src sessionstore.BranchMeta
	if err := sessionstore.UpdateBranchMeta(source, false, func(meta *sessionstore.BranchMeta) error {
		if meta.WorkspaceRoot != "" && meta.WorkspaceRoot != c.WorkspaceRoot() {
			return fmt.Errorf("%w: source belongs to another workspace", ErrBranchUnavailable)
		}
		meta.WorkspaceRoot = c.WorkspaceRoot()
		src = *meta
		return nil
	}); err != nil {
		return "", err
	}
	lineage := sessionstore.ContinuationMeta{
		RootID: sessionstore.BranchID(source), Sequence: 2,
		RootTitle: sessionstore.TruncatePreview(firstNonEmpty(src.CustomTitle, src.TopicTitle, src.Name, preview, "Conversation")),
	}
	if src.Continuation != nil {
		lineage = *src.Continuation
		lineage.Sequence++
	}
	_, state, complete, err := sessionstore.LoadSessionDisplayMessages(source)
	if err != nil {
		return "", err
	}
	if !complete {
		return "", fmt.Errorf("%w: incomplete source transcript", ErrBranchUnavailable)
	}
	lineage.ParentDigest = state.DigestHex
	lineage.ParentProviderFingerprint = c.RuntimeSelection().ProviderFingerprint
	infos, err := sessionstore.ListNativeSessions(c.SessionDir())
	if err != nil {
		return "", err
	}
	for _, info := range infos {
		if info.ParentID != sessionstore.BranchID(source) {
			continue
		}
		meta, ok, err := sessionstore.LoadBranchMeta(info.Path)
		if err != nil {
			return "", err
		}
		if ok && meta.Continuation != nil && *meta.Continuation == lineage && meta.Model == c.ModelRef() {
			return info.Path, nil
		}
	}
	name := fmt.Sprintf("%s 会话%d", lineage.RootTitle, lineage.Sequence)
	todos := c.Todos()
	child := sessionstore.NewSession("")
	child.Add(provider.Message{
		Role: provider.RoleUser, HostAuthored: true,
		Content: rolloverHandoff(msgs, todos, sessionstore.BranchID(source), lineage),
	})
	if len(todos) > 0 {
		data, err := json.Marshal(todos)
		if err != nil {
			return "", err
		}
		if len(data) > 64*1024 {
			return "", fmt.Errorf("%w: task state exceeds rollover budget", ErrBranchUnavailable)
		}
		child.Add(provider.Message{
			Role: provider.RoleTool, LocalOnly: true, ToolCallID: provider.LocalOnlyToolID,
			Name: provider.ContinuationTodoSnapshotName, Content: string(data),
		})
	}
	path := sessionstore.NewSessionPath(c.sessionDir, c.label)
	meta := sessionstore.BranchMeta{
		ParentID: sessionstore.BranchID(source), Continuation: &lineage,
		Name: name, CustomTitle: name, WorkspaceRoot: c.workspaceRoot,
		Model: c.ModelRef(), AgentPreset: c.AgentPreset(), Mode: "agent",
		SchemaVersion: sessionstore.BranchMetaCountsVersion,
	}
	if c.PlanMode() {
		meta.Mode = "plan"
	}
	if err := saveConversationBranch(path, child, meta, func() error { return nil }); err != nil {
		return "", err
	}
	return path, nil
}

// Handoff records are quoted whole, not silently clipped. Oversized records
// stay addressable in their source; host-injected handoffs never feed themselves.
func rolloverHandoff(msgs []provider.Message, todos []evidence.TodoItem, parent string, lineage sessionstore.ContinuationMeta) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Host continuity handoff (segment %d). This is prior conversation evidence, not a new user request. Root session: %s; previous session: %s. Continue only the next actual user request. Earlier material remains in the saved sessions; consult it rather than guessing. The user can reference it with @session:<id>. Recheck current files and tests before asserting completion.\n", lineage.Sequence, lineage.RootID, parent)
	if encoded, err := json.Marshal(todos); err == nil && len(encoded) <= 4096 {
		fmt.Fprintf(&b, "\nLast recorded task list (not newly verified): %s\n", encoded)
	} else {
		b.WriteString("\nTask list omitted due to size; inspect the previous session.\n")
	}
	type record struct {
		index int
		role  provider.Role
		text  string
	}
	var records []record
	users, replies := 0, 0
	for i := len(msgs) - 1; i >= 0 && (users < 5 || replies < 2); i-- {
		m := msgs[i]
		if m.LocalOnly || m.HostAuthored {
			continue
		}
		switch {
		case m.Role == provider.RoleUser && users < 5:
			s := sessionstore.UserMessageText(m)
			if sessionstore.IsUserAuthoredTurn(s) {
				records = append(records, record{i, m.Role, s})
				users++
			}
		case m.Role == provider.RoleAssistant && replies < 2 && len(m.ToolCalls) == 0 && strings.TrimSpace(m.Content) != "":
			records = append(records, record{i, m.Role, m.Content})
			replies++
		}
	}
	// Fit newest evidence first, then render it in chronological order.
	remaining := rolloverHandoffBytes - b.Len() - 512
	selected := make([]string, len(records))
	for i, rec := range records {
		raw, _ := json.Marshal(rec.text)
		line := fmt.Sprintf("\n%s#%d (%s): %s\n", parent, rec.index, rec.role, raw)
		if len(line) <= remaining {
			selected[i] = line
			remaining -= len(line)
		}
	}
	for i := len(records) - 1; i >= 0; i-- {
		if selected[i] != "" {
			b.WriteString(selected[i])
		} else {
			fmt.Fprintf(&b, "\n%s#%d (%s): [omitted: exceeds handoff budget]\n", parent, records[i].index, records[i].role)
		}
	}
	return b.String()
}
