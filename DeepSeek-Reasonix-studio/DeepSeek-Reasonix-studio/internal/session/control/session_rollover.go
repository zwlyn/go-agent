package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/runtime/constraints"
	"reasonix/internal/safety/evidence"
	"reasonix/internal/state/sessionstore"
)

const (
	rolloverHandoffBytes     = 16 * 1024
	rolloverHandoffReserve   = 512
	rolloverTodoSummaryBytes = 2 * 1024
	rolloverTodoItemRunes    = 160
	rolloverRequirementBytes = 2 * 1024
	rolloverRequirementMax   = 8
	rolloverRequirementRunes = 200
	rolloverRecentUsers      = 5
	rolloverRecentReplies    = 2
)

// Rollover saves a bounded, host-authored handoff in a new conversation.
// Opening the returned path is a separate operation owned by the frontend.
func (c *Controller) Rollover() (string, error) {
	return c.rollover(0)
}

// midTurnRolloverContinuePrompt is the bounded synthetic prompt used after a
// clean tool-boundary rotation; the child handoff already carries the task
// state, todos and constraints, so the model resumes rather than restarting.
const midTurnRolloverContinuePrompt = "The host rotated this session at a safe tool boundary because the context reached its rollover threshold. Continue the interrupted task from the Host continuity handoff above. Re-check current file state before editing and keep going; do not ask the user to restate the task."

const maxMidTurnRolloverChain = 3

const midTurnRolloverContinueInPlacePrompt = "The host paused this turn at a safe tool boundary because the context reached its rollover threshold, but session rotation was unavailable. Continue the interrupted task from the conversation above. Re-check current file state before editing and keep going; do not ask the user to restate the task."

// rotateForMidTurnRollover creates the continuation session and adopts it when
// auto rollover is configured and still due. It never runs while a turn is
// active; callers invoke it after the interrupted turn has released the gate.
func (c *Controller) rotateForMidTurnRollover() (bool, error) {
	ratio := c.midTurnRolloverRatio
	if !(ratio > 0.10 && ratio < 0.95) {
		return false, nil
	}
	before := c.SessionPath()
	path, err := c.RolloverIfDue(ratio)
	if err != nil {
		return false, err
	}
	if path == "" {
		// Another host (for example the TUI's end-of-turn hook) may have
		// rotated first; adopt nothing here but report that rotation happened.
		return c.SessionPath() != before && c.SessionPath() != "", nil
	}
	child, err := sessionstore.LoadSession(path)
	if err != nil {
		return false, err
	}
	if err := c.Resume(child, path); err != nil {
		return false, err
	}
	c.sink.Emit(event.Event{
		Kind: event.Notice, Level: event.LevelInfo, Code: event.NoticeCodeContextRollover,
		Text: "context threshold reached mid-task; continuing in a new session",
	})
	return true, nil
}

// runMidTurnContinuation runs the synthetic continuation turn in the rotated
// session (or in place when rotation was unavailable).
func (c *Controller) runMidTurnContinuation(ctx context.Context) error {
	return c.runTurnLoop(ctx, orchestratedTurn{
		input:     midTurnRolloverContinuePrompt,
		raw:       midTurnRolloverContinuePrompt,
		synthetic: true,
	})
}

// runMidTurnContinuationInPlace resumes the interrupted task in the same
// session when rotation is unavailable, with the mid-turn check suppressed so
// it does not trip again in this continuation.
func (c *Controller) runMidTurnContinuationInPlace(ctx context.Context) error {
	ctx = agent.WithMidTurnRolloverDisabled(ctx)
	return c.runTurnLoop(ctx, orchestratedTurn{
		input:     midTurnRolloverContinueInPlacePrompt,
		raw:       midTurnRolloverContinueInPlacePrompt,
		synthetic: true,
	})
}

// resumeAfterMidTurnRollover is the async path's post-turn hook: once the
// interrupted turn's gate is released it rotates, adopts the child and starts
// the continuation turn automatically.
func (c *Controller) noteMidTurnRolloverStep() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.midTurnRolloverChain++
	return c.midTurnRolloverChain
}

func (c *Controller) resetMidTurnRolloverChain() {
	c.mu.Lock()
	c.midTurnRolloverChain = 0
	c.mu.Unlock()
}

// resumeAfterMidTurnRollover is the async path's post-turn hook: once the
// interrupted turn's gate is released it rotates, adopts the child and starts
// the continuation turn automatically. sourcePath/sourceLen identify the
// interrupted session; if a person submitted new input or switched to another
// conversation meanwhile, the continuation is abandoned instead of intruding.
// forceInPlace is set when the consecutive-rotation cap was reached.
func (c *Controller) resumeAfterMidTurnRollover(forceInPlace bool, sourcePath string, sourceLen int) {
	for i := 0; i < 250 && c.turnActive(); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if c.turnActive() {
		return
	}
	if c.SessionPath() == sourcePath && c.executor != nil && c.executor.Session() != nil && c.executor.Session().Len() != sourceLen {
		c.sink.Emit(event.Event{Kind: event.Notice, Level: event.LevelInfo, Code: event.NoticeCodeContextRollover,
			Text: "mid-task continuation skipped because new input arrived in the session"})
		return
	}
	adoptedExisting := false
	if c.SessionPath() != sourcePath && c.SessionPath() != "" {
		// Another surface may have rotated the interrupted session first; only
		// continue when the current path is its continuation child. Any other
		// session means a person switched conversations.
		meta, okMeta, metaErr := sessionstore.LoadBranchMeta(c.SessionPath())
		if metaErr != nil || !okMeta || meta.ParentID != sessionstore.BranchID(sourcePath) {
			c.sink.Emit(event.Event{Kind: event.Notice, Level: event.LevelInfo, Code: event.NoticeCodeContextRollover,
				Text: "mid-task continuation skipped because another conversation became active"})
			return
		}
		adoptedExisting = true
	}
	before := c.SessionPath()
	ok, err := false, error(nil)
	if !forceInPlace && !adoptedExisting {
		ok, err = c.rotateForMidTurnRollover()
	}
	if err != nil {
		c.sink.Emit(event.Event{Kind: event.Notice, Level: event.LevelWarn, Code: event.NoticeCodeContextRollover,
			Text: "automatic mid-task rollover failed: " + err.Error()})
	}
	if !adoptedExisting && (err != nil || !ok || forceInPlace) && c.SessionPath() == before {
		res := c.runGuarded(func(ctx context.Context) error { return c.runMidTurnContinuationInPlace(ctx) })
		if res != turnStarted {
			c.sink.Emit(event.Event{Kind: event.Notice, Level: event.LevelInfo, Code: event.NoticeCodeContextRollover,
				Text: "mid-task continuation was not started because another input took precedence"})
		}
		return
	}
	res := c.runGuarded(func(ctx context.Context) error { return c.runMidTurnContinuation(ctx) })
	if res != turnStarted {
		c.sink.Emit(event.Event{Kind: event.Notice, Level: event.LevelInfo, Code: event.NoticeCodeContextRollover,
			Text: "mid-task continuation was not started because another input took precedence"})
	}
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
	if c.CompositionBinding() != nil {
		return "", fmt.Errorf("%w: rollover requires an ordinary conversation without a composition binding", ErrBranchUnavailable)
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
	sourceSegment := 1
	if src.Continuation != nil {
		sourceSegment = src.Continuation.Sequence
	}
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
	// Offer explicit durable preferences as held memory suggestions (ask mode
	// only; never writes memory on its own).
	c.proposeRolloverMemoryCandidates(msgs)
	if goalData := c.goals.snapshotStateData(todos); len(goalData) > 0 {
		if err := writeGoalStateData(goalStatePath(path), goalData); err != nil {
			return "", err
		}
	}
	if constraints := mergeRolloverContinuationLedger(source, sessionstore.BranchID(source), sourceSegment, msgs); len(constraints) > 0 {
		if err := writeContinuationLedger(path, constraints); err != nil {
			return "", err
		}
	}
	return path, nil
}

// Handoff records are quoted whole, not silently clipped. Oversized records
// stay addressable in their source; host-injected handoffs never feed themselves.
// The handoff is structured so long-running work keeps its state even when the
// latest five messages are not the whole story: task state is always summarized
// (including when the full JSON is larger than the old 4 KiB cutoff), older user
// requirement lines are quoted as candidates, and recent assistant conclusions
// include mid-turn text when there are not enough plain replies.
func rolloverHandoff(msgs []provider.Message, todos []evidence.TodoItem, parent string, lineage sessionstore.ContinuationMeta) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Host continuity handoff (segment %d). This is prior conversation evidence, not a new user request. Root session: %s; previous session: %s. Continue only the next actual user request. Earlier material remains in the saved sessions; consult it rather than guessing. The user can reference it with @session:<id>. Recheck current files and tests before asserting completion.\n", lineage.Sequence, lineage.RootID, parent)
	b.WriteString("\n")
	b.WriteString(rolloverTodoSummary(todos, rolloverTodoSummaryBytes))
	if constraintBlock := constraints.BlockFromMessages(msgs); constraintBlock != "" {
		if r := []rune(constraintBlock); len(r) > 2048 {
			constraintBlock = string(r[:2048]) + "\n</task-constraints>"
		}
		b.WriteString("\n")
		b.WriteString(constraintBlock)
		b.WriteString("\n")
	}
	if candidates := constraints.RenderPreferenceCandidates(constraints.Preferences(msgs)); candidates != "" {
		b.WriteString("\n")
		b.WriteString(candidates)
		b.WriteString("\n")
	}

	users := rolloverRecentUsersFor(msgs)
	recentUserIdx := make(map[int]bool, len(users))
	for _, rec := range users {
		recentUserIdx[rec.index] = true
	}
	replies := rolloverRecentRepliesFor(msgs)
	if section := rolloverRequirementSection(msgs, recentUserIdx, parent, rolloverRequirementBytes); section != "" {
		b.WriteString("\n")
		b.WriteString(section)
	}
	remaining := rolloverHandoffBytes - b.Len() - rolloverHandoffReserve
	if remaining < 0 {
		remaining = 0
	}
	userBudget := remaining * 2 / 3
	userSection, userUsed := renderRolloverRecords("Recent user messages (verbatim, oldest first):", users, userBudget, parent)
	b.WriteString(userSection)
	replyBudget := remaining - userUsed
	if replyBudget < 0 {
		replyBudget = 0
	}
	replySection, _ := renderRolloverRecords("Recent assistant conclusions (verbatim):", replies, replyBudget, parent)
	b.WriteString(replySection)
	return b.String()
}

type rolloverRecord struct {
	index int
	role  string
	text  string
}

func rolloverTruncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i] + "…"
		}
		count++
	}
	return s
}

// rolloverTodoSummary always renders a bounded readable summary instead of
// dropping the whole task list when its JSON exceeds the old 4 KiB threshold.
func rolloverTodoSummary(todos []evidence.TodoItem, maxBytes int) string {
	var b strings.Builder
	if len(todos) == 0 {
		b.WriteString("Task state (recorded, not newly verified): none recorded.\n")
		return b.String()
	}
	counts := map[string]int{}
	for _, item := range todos {
		counts[item.Status]++
	}
	known := counts["in_progress"] + counts["pending"] + counts["completed"]
	fmt.Fprintf(&b, "Task state (recorded, not newly verified): %d items (%d in_progress, %d pending, %d completed", len(todos), counts["in_progress"], counts["pending"], counts["completed"])
	if other := len(todos) - known; other > 0 {
		fmt.Fprintf(&b, ", %d other", other)
	}
	b.WriteString(").\n")
	rank := func(status string) int {
		switch status {
		case "in_progress":
			return 0
		case "pending":
			return 1
		case "completed":
			return 3
		default:
			return 2
		}
	}
	ordered := append([]evidence.TodoItem(nil), todos...)
	sort.SliceStable(ordered, func(i, j int) bool { return rank(ordered[i].Status) < rank(ordered[j].Status) })
	omitted := 0
	for i, item := range ordered {
		content := strings.Join(strings.Fields(item.Content), " ")
		content = rolloverTruncateRunes(content, rolloverTodoItemRunes)
		line := fmt.Sprintf("- [%s] %s", item.Status, content)
		if item.StepID != "" {
			line += " (step_id=" + rolloverTruncateRunes(item.StepID, 48) + ")"
		}
		line += "\n"
		markerLen := 0
		if i < len(ordered)-1 {
			markerLen = 56
		}
		if b.Len()+len(line)+markerLen > maxBytes {
			omitted = len(ordered) - i
			break
		}
		b.WriteString(line)
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "- ... (%d more items omitted)\n", omitted)
	}
	return b.String()
}

func rolloverRecentUsersFor(msgs []provider.Message) []rolloverRecord {
	var users []rolloverRecord
	for i := len(msgs) - 1; i >= 0 && len(users) < rolloverRecentUsers; i-- {
		m := msgs[i]
		if m.LocalOnly || m.HostAuthored || m.Role != provider.RoleUser {
			continue
		}
		text := sessionstore.UserMessageText(m)
		if !sessionstore.IsUserAuthoredTurn(text) {
			continue
		}
		users = append(users, rolloverRecord{index: i, role: "user", text: text})
	}
	return users
}

func rolloverRecentRepliesFor(msgs []provider.Message) []rolloverRecord {
	var replies []rolloverRecord
	selected := map[int]bool{}
	for i := len(msgs) - 1; i >= 0 && len(replies) < rolloverRecentReplies; i-- {
		m := msgs[i]
		if m.LocalOnly || m.HostAuthored || m.Role != provider.RoleAssistant || len(m.ToolCalls) != 0 || strings.TrimSpace(m.Content) == "" {
			continue
		}
		replies = append(replies, rolloverRecord{index: i, role: "assistant", text: m.Content})
		selected[i] = true
	}
	// Coding turns often end mid-tool-loop; their assistant message carries
	// tool calls, which the old filter skipped entirely. Fill missing reply
	// slots with the newest mid-turn assistant text, clearly labelled.
	for i := len(msgs) - 1; i >= 0 && len(replies) < rolloverRecentReplies; i-- {
		m := msgs[i]
		if m.LocalOnly || m.HostAuthored || m.Role != provider.RoleAssistant || selected[i] || strings.TrimSpace(m.Content) == "" {
			continue
		}
		replies = append(replies, rolloverRecord{index: i, role: "assistant (with tool calls)", text: m.Content})
		selected[i] = true
	}
	return replies
}

func rolloverIsRequirementLine(line string) bool {
	lower := strings.ToLower(line)
	for _, marker := range []string{
		"必须", "不要", "禁止", "务必", "只能", "不能", "默认", "要求", "保持",
		"must", "never", "always", "do not", "don't", "require", "only", "default",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// rolloverRequirementSection quotes candidate requirement lines from older user
// messages that are not already among the recent verbatim records. It is a
// deterministic, bounded recall aid, explicitly labelled as not verified.
func rolloverRequirementSection(msgs []provider.Message, skip map[int]bool, parent string, maxBytes int) string {
	var lines []string
	seen := map[string]bool{}
	used := 128
	for i := len(msgs) - 1; i >= 0 && len(lines) < rolloverRequirementMax; i-- {
		if skip[i] {
			continue
		}
		m := msgs[i]
		if m.LocalOnly || m.HostAuthored || m.Role != provider.RoleUser {
			continue
		}
		text := sessionstore.UserMessageText(m)
		if !sessionstore.IsUserAuthoredTurn(text) {
			continue
		}
		for _, raw := range strings.Split(text, "\n") {
			line := strings.Join(strings.Fields(raw), " ")
			if len([]rune(line)) < 4 || !rolloverIsRequirementLine(line) {
				continue
			}
			key := strings.ToLower(line)
			if seen[key] {
				continue
			}
			seen[key] = true
			quoted := rolloverTruncateRunes(line, rolloverRequirementRunes)
			rawJSON, _ := json.Marshal(quoted)
			entry := fmt.Sprintf("- %s#%d: %s\n", parent, i, rawJSON)
			if used+len(entry) > maxBytes || len(lines) >= rolloverRequirementMax {
				return rolloverRequirementBlock(lines)
			}
			lines = append(lines, strings.TrimSuffix(entry, "\n"))
			used += len(entry)
		}
	}
	return rolloverRequirementBlock(lines)
}

func rolloverRequirementBlock(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Requirement candidates quoted from older user messages (verbatim excerpts, possibly truncated; not verified):\n")
	for _, line := range lines {
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}

// renderRolloverRecords fits the newest records first inside budget, then
// renders them in their original chronological order (records arrive newest
// first). Omitted records are left as explicit markers so the model knows the
// handoff was truncated rather than absent.
func renderRolloverRecords(title string, records []rolloverRecord, budget int, parent string) (string, int) {
	if len(records) == 0 || budget < 96 {
		return "", 0
	}
	var body strings.Builder
	body.WriteString("\n" + title + "\n")
	remaining := budget - body.Len()
	if remaining <= 0 {
		return "", 0
	}
	lines := make([]string, len(records))
	for i, rec := range records { // newest first
		raw, _ := json.Marshal(rec.text)
		line := fmt.Sprintf("%s#%d (%s): %s\n", parent, rec.index, rec.role, raw)
		marker := fmt.Sprintf("%s#%d (%s): [omitted: exceeds handoff budget]\n", parent, rec.index, rec.role)
		if len(line) <= remaining {
			lines[i] = line
			remaining -= len(line)
		} else if len(marker) <= remaining {
			lines[i] = marker
			remaining -= len(marker)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- { // oldest first
		if lines[i] != "" {
			body.WriteString(lines[i])
		}
	}
	return body.String(), budget - remaining
}
