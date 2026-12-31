package control

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/contract/provider"
	"reasonix/internal/state/sessionstore"
	"reasonix/internal/state/store"
)

func TestContinuationRecallAcrossSegments(t *testing.T) {
	c, _, _ := runTwoTurns(t)
	c.modelRef = "local-qwen-test"
	rootPath := c.SessionPath()
	c.executor.Session().Add(provider.Message{Role: provider.RoleUser, Content: "库存交接要求：必须匹配已签订协议"})
	segment2, err := c.Rollover()
	if err != nil {
		t.Fatal(err)
	}
	child, err := sessionstore.LoadSession(segment2)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(child, segment2); err != nil {
		t.Fatal(err)
	}
	c.executor.Session().Add(provider.Message{Role: provider.RoleUser, Content: "下一阶段处理报表格式"})
	segment3, err := c.Rollover()
	if err != nil {
		t.Fatal(err)
	}
	child, err = sessionstore.LoadSession(segment3)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(child, segment3); err != nil {
		t.Fatal(err)
	}
	got := c.Compose("库存交接已签订协议")
	if !strings.Contains(got, "必须匹配已签订协议") || !strings.Contains(got, sessionstore.BranchID(rootPath)) {
		t.Fatalf("original evidence not retrieved: %q", got)
	}
	audit := c.LastContinuationRecall()
	if !audit.Injected || audit.InjectedBytes == 0 || audit.InjectedAnchors == 0 ||
		audit.ScannedSessions == 0 || audit.QueryTerms == 0 || !audit.Complete || audit.Reason != "" {
		t.Fatalf("recall audit did not record the injected decision: %+v", audit)
	}
	if strings.Contains(got, "Host continuity handoff") || len(c.continuationRecall("库存交接已签订协议")) > continuationRecallBytes {
		t.Fatalf("synthetic or excessive evidence: %q", got)
	}
	c.modelRef = "cloud-test"
	if got := c.continuationRecall("库存交接"); got != "" {
		t.Fatalf("history automatically transferred after model change: %q", got)
	}
	if audit := c.LastContinuationRecall(); audit.Injected || audit.Reason != "model changed" {
		t.Fatalf("model-change skip not audited: %+v", audit)
	}
}

// The root session's opening user messages carry the original goal and hard
// constraints. They must reach a continuation even when the new question
// shares no bigram with the old wording; the matched-passage path needs a
// lexical overlap and silently returns only filler-free nothing otherwise.
func TestContinuationRecallKeepsRootOpeningAnchorsWithoutKeywordMatch(t *testing.T) {
	c, _, _ := runTwoTurns(t)
	c.modelRef = "local-qwen-test"
	fp := c.RuntimeSelection().ProviderFingerprint

	root := sessionstore.NewSession("anchor root")
	root.Add(provider.Message{Role: provider.RoleUser, Content: "项目背景：仓库运营部计划本季度上线盘点差异处理流程。"})
	root.Add(provider.Message{Role: provider.RoleUser, Content: "硬性规范 ALPHA-481：任何盘点差异超过 3 件的批次，必须由两名仓管共同复核，并在交接单上登记批号 ZX-7731。"})
	root.Add(provider.Message{Role: provider.RoleUser, Content: "补充规范 BETA-207：扫描件必须在 48 小时内上传到档案柜 K-52。"})
	root.Add(provider.Message{Role: provider.RoleUser, Content: "第四条 GAMMA-999：所有汇总必须抄送总部。"})
	for i := 1; i <= 8; i++ {
		root.Add(provider.Message{Role: provider.RoleUser, Content: fmt.Sprintf("第 %d 批盘点记录：货位 A-01-00%d 账面 80 实盘 78 差 2。", i, i)})
		root.Add(provider.Message{Role: provider.RoleAssistant, Content: fmt.Sprintf("已收到第 %d 批。", i)})
	}
	rootPath := sessionstore.NewSessionPath(c.SessionDir(), "anchor-root")
	if err := root.Save(rootPath); err != nil {
		t.Fatal(err)
	}
	rootID := sessionstore.BranchID(rootPath)
	if err := sessionstore.UpdateBranchMeta(rootPath, false, func(m *sessionstore.BranchMeta) error {
		m.Name = "Anchor root"
		m.Model = c.ModelRef()
		m.WorkspaceRoot = c.WorkspaceRoot()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, state, intact, err := sessionstore.LoadSessionDisplayMessages(rootPath)
	if err != nil || !intact {
		t.Fatalf("root identity: %v intact=%v", err, intact)
	}

	child := sessionstore.NewSession("")
	child.Add(provider.Message{Role: provider.RoleUser, HostAuthored: true, Content: "Host continuity handoff (segment 2)."})
	childPath := sessionstore.NewSessionPath(c.SessionDir(), "anchor-child")
	if err := child.Save(childPath); err != nil {
		t.Fatal(err)
	}
	if err := sessionstore.UpdateBranchMeta(childPath, false, func(m *sessionstore.BranchMeta) error {
		m.Name = "Anchor child"
		m.Model = c.ModelRef()
		m.WorkspaceRoot = c.WorkspaceRoot()
		m.ParentID = rootID
		m.Continuation = &sessionstore.ContinuationMeta{
			RootID: rootID, RootTitle: "Anchor", Sequence: 2,
			ParentDigest: state.DigestHex, ParentProviderFingerprint: fp,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	loaded, err := sessionstore.LoadSession(childPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(loaded, childPath); err != nil {
		t.Fatal(err)
	}
	// This question shares no bigram with the constraint wording on purpose.
	got := c.continuationRecall("最开头那段交代里，有一条：差额到一定数目就得由俩人一起核对，还要留下一串编码。这个门槛值和那串编码分别是什么？只输出这两个值。")
	if !strings.Contains(got, "ALPHA-481") || !strings.Contains(got, "ZX-7731") || !strings.Contains(got, "BETA-207") {
		t.Fatalf("root opening anchors lost without keyword overlap: %s", got)
	}
	if strings.Contains(got, "GAMMA-999") {
		t.Fatalf("anchors are not bounded to the root opening: %s", got)
	}
	if len(got) > continuationRecallBytes {
		t.Fatalf("anchored recall exceeded the injection budget: %d", len(got))
	}
}

// Root anchors are capped at half the injection budget so long opening
// messages cannot starve a query-matched passage.
func TestContinuationRecallAnchorBudgetLeavesMatchedRoom(t *testing.T) {
	anchors := make([]continuationPassage, 0, 3)
	for i := 0; i < 3; i++ {
		anchors = append(anchors, continuationPassage{
			Session: "root", Segment: 1, Index: i, Role: provider.RoleUser,
			Excerpt: strings.Repeat("锚", 640),
		})
	}
	excerpt := "TARGET_FACT_42 " + strings.Repeat("证", 600)
	docs := []continuationDocument{{
		passage: continuationPassage{
			Session: "root", Segment: 1, Index: 9, StartRune: 0,
			Role: provider.RoleUser, Excerpt: excerpt,
		},
		counts: map[string]int{"target_fact_42": 1},
		length: 10,
	}}
	got := renderContinuationRecall([]string{"target_fact_42"}, docs, anchors, true)
	if !strings.Contains(got, "TARGET_FACT_42") {
		t.Fatalf("anchors starved query-matched evidence: %.300s", got)
	}
	if len(got) > continuationRecallBytes {
		t.Fatalf("recall exceeded injection budget: %d", len(got))
	}
}

// Adjacent 640-rune windows overlap by design; the same range must not be
// injected twice when both windows match the query.
func TestContinuationRecallMergesOverlappingPassages(t *testing.T) {
	body := strings.Repeat("a", 544) + "NEEDLE " + strings.Repeat("b", 90)
	passage := continuationPassage{Session: "s", Segment: 1, Index: 3, Role: provider.RoleUser}
	first := passage
	first.StartRune = 0
	first.Excerpt = body[:640]
	second := passage
	second.StartRune = 544
	second.Excerpt = body[544:]
	docs := []continuationDocument{
		{passage: first, counts: map[string]int{"needle": 1}, length: 10},
		{passage: second, counts: map[string]int{"needle": 1}, length: 10},
	}
	got := renderContinuationRecall([]string{"needle"}, docs, nil, true)
	if strings.Count(got, `"session":"s"`) != 1 {
		t.Fatalf("overlapping passages injected more than once: %.400s", got)
	}
	if !strings.Contains(got, "NEEDLE") {
		t.Fatalf("matched passage missing: %.400s", got)
	}
}

func TestContinuationRecallReusesVerifiedLineageCache(t *testing.T) {
	c, _, _ := runTwoTurns(t)
	c.modelRef = "matrix-model"
	paths := seedContinuationMatrix(t, c, 2, "", false)

	first := c.continuationRecall("SCOPE_001")
	audit := c.LastContinuationRecall()
	if strings.Contains(first, "VALUE_001_Z9") == false || audit.CacheHit {
		t.Fatalf("first recall should scan and hit evidence: %s audit=%+v", first, audit)
	}
	// Simulate a fresh process: drop the in-memory copy and prove the verified
	// chain cache on disk can be reused after stat validation.
	c.storeContinuationLineage(nil)
	matches, _ := filepath.Glob(filepath.Join(continuationDiskCacheDir(), "*.gob"))
	if len(matches) == 0 {
		t.Fatal("persistent lineage cache file was not written")
	}
	second := c.continuationRecall("SCOPE_001")
	audit = c.LastContinuationRecall()
	if second != first || !audit.CacheHit {
		t.Fatalf("second recall should reuse the verified lineage cache: audit=%+v", audit)
	}

	// Ancestor files stay authoritative: any change must invalidate both cache
	// copies and re-run digest verification before recall can use evidence.
	changed, err := sessionstore.LoadSession(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	changed.Add(provider.Message{Role: provider.RoleUser, Content: "Root revision changed after rollover."})
	if err := changed.Save(paths[0]); err != nil {
		t.Fatal(err)
	}
	third := c.continuationRecall("SCOPE_001")
	audit = c.LastContinuationRecall()
	if audit.CacheHit || !strings.Contains(third, "not available") || strings.Contains(third, "VALUE_001_Z9") {
		t.Fatalf("changed ancestor was served from stale cache: %s audit=%+v", third, audit)
	}
}

func TestContinuationRecallAnchorsLongRootRequirements(t *testing.T) {
	c, _, _ := runTwoTurns(t)
	c.modelRef = "local-qwen-test"
	fp := c.RuntimeSelection().ProviderFingerprint
	filler := strings.Repeat("这是一段背景说明，用来把真正的硬性约束推到很靠后的位置。", 24)
	root := sessionstore.NewSession("long root")
	root.Add(provider.Message{Role: provider.RoleUser, Content: "项目开头的背景说明：\n" + filler + "\n硬性约束 LATE-882：发布之前必须跑完完整回归测试。\n后面还有普通描述。"})
	rootPath := sessionstore.NewSessionPath(c.SessionDir(), "long-root")
	if err := root.Save(rootPath); err != nil {
		t.Fatal(err)
	}
	rootID := sessionstore.BranchID(rootPath)
	if err := sessionstore.UpdateBranchMeta(rootPath, false, func(m *sessionstore.BranchMeta) error {
		m.Name = "Long root"
		m.Model = c.ModelRef()
		m.WorkspaceRoot = c.WorkspaceRoot()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, state, intact, err := sessionstore.LoadSessionDisplayMessages(rootPath)
	if err != nil || !intact {
		t.Fatalf("root identity: %v intact=%v", err, intact)
	}
	child := sessionstore.NewSession("")
	child.Add(provider.Message{Role: provider.RoleUser, HostAuthored: true, Content: "Host continuity handoff (segment 2)."})
	childPath := sessionstore.NewSessionPath(c.SessionDir(), "long-root-child")
	if err := child.Save(childPath); err != nil {
		t.Fatal(err)
	}
	if err := sessionstore.UpdateBranchMeta(childPath, false, func(m *sessionstore.BranchMeta) error {
		m.Name = "Long root child"
		m.Model = c.ModelRef()
		m.WorkspaceRoot = c.WorkspaceRoot()
		m.ParentID = rootID
		m.Continuation = &sessionstore.ContinuationMeta{
			RootID: rootID, RootTitle: "Long root", Sequence: 2,
			ParentDigest: state.DigestHex, ParentProviderFingerprint: fp,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	loaded, err := sessionstore.LoadSession(childPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(loaded, childPath); err != nil {
		t.Fatal(err)
	}
	got := c.continuationRecall("接下来怎么收尾？")
	if !strings.Contains(got, "LATE-882") || !strings.Contains(got, "必须跑完完整回归测试") {
		t.Fatalf("long opening requirement beyond 640 runes was not anchored: %s", got)
	}
	if audit := c.LastContinuationRecall(); audit.InjectedAnchors < 2 {
		t.Fatalf("expected head and requirement anchors, got %+v", audit)
	}
}

func TestContinuationRecallIndexesVerifiedToolReceipts(t *testing.T) {
	c, _, _ := runTwoTurns(t)
	c.modelRef = "local-qwen-test"
	c.executor.Session().Add(provider.Message{
		Role: provider.RoleAssistant, Content: "Planned verification step ALPHA_STEP_5512.",
		ToolCalls: []provider.ToolCall{{ID: "call_regression", Name: "bash"}},
	})
	c.executor.Session().Add(provider.Message{
		Role: provider.RoleTool, ToolCallID: "call_regression", Name: "bash",
		Content: "go test ./... PASS receipt REGRESSION_RECEIPT_4821",
	})
	c.executor.Session().Add(provider.Message{
		Role: provider.RoleTool, LocalOnly: true, ToolCallID: provider.LocalOnlyToolID,
		Name: provider.LocalOnlyToolName, Content: "HIDDEN_LOCAL_ONLY_7731",
	})
	segment2, err := c.Rollover()
	if err != nil {
		t.Fatal(err)
	}
	child, err := sessionstore.LoadSession(segment2)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(child, segment2); err != nil {
		t.Fatal(err)
	}

	got := c.continuationRecall("REGRESSION_RECEIPT_4821")
	if !strings.Contains(got, "REGRESSION_RECEIPT_4821") || !strings.Contains(got, `"role":"tool"`) ||
		!strings.Contains(got, `"tool":"bash"`) {
		t.Fatalf("tool receipt was not recalled with its role/tool: %s", got)
	}
	if got := c.continuationRecall("ALPHA_STEP_5512"); !strings.Contains(got, "Planned verification step ALPHA_STEP_5512") {
		t.Fatalf("assistant text accompanying tool calls was not recalled: %s", got)
	}
	if got := c.continuationRecall("HIDDEN_LOCAL_ONLY_7731"); strings.Contains(got, "HIDDEN_LOCAL_ONLY_7731") {
		t.Fatalf("local-only tool record leaked into recall: %s", got)
	}

	// The cached lineage (gob round-trip) must keep the tool metadata too.
	c.storeContinuationLineage(nil)
	again := c.continuationRecall("REGRESSION_RECEIPT_4821")
	if !strings.Contains(again, `"tool":"bash"`) || !strings.Contains(again, "REGRESSION_RECEIPT_4821") {
		t.Fatalf("tool receipt lost after disk cache reuse: %s", again)
	}
}

func TestContinuationRecallMatchesIdentifierSubtokens(t *testing.T) {
	terms := continuationTerms("rollover_handoff_bytes maxRetryCount")
	termSet := map[string]bool{}
	for _, term := range terms {
		termSet[term] = true
	}
	for _, want := range []string{"rollover_handoff_bytes", "maxretrycount"} {
		if !termSet[want] {
			t.Fatalf("full identifier %q missing from query terms %v", want, terms)
		}
	}
	if termSet["rollover"] || termSet["handoff"] {
		t.Fatalf("query terms must not fan out into generic identifier sub-tokens: %v", terms)
	}
	scopeTerms := continuationTerms("SCOPE_001")
	if len(scopeTerms) != 1 || scopeTerms[0] != "scope_001" {
		t.Fatalf("exact compound query expanded unexpectedly: %v", scopeTerms)
	}
	tokens := continuationTokens("hello rolloverHandoffBytes foo_bar")
	counts := map[string]int{}
	for _, tok := range tokens {
		counts[tok]++
	}
	if counts["hello"] != 1 || counts["rollover"] != 1 || counts["handoff"] != 1 ||
		counts["bytes"] != 1 || counts["foo"] != 1 || counts["bar"] != 1 {
		t.Fatalf("unexpected identifier token counts: %v", counts)
	}
	if counts["rolloverhandoffbytes"] != 1 || counts["foo_bar"] != 1 {
		t.Fatalf("full identifier tokens must stay searchable: %v", counts)
	}

	c, _, _ := runTwoTurns(t)
	c.modelRef = "local-qwen-test"
	c.executor.Session().Add(provider.Message{
		Role:    provider.RoleUser,
		Content: "配置项：rolloverHandoffBytes 上限保持 ROLLOVER_LIMIT_4410，maxRetryCount 固定为 7。",
	})
	segment2, err := c.Rollover()
	if err != nil {
		t.Fatal(err)
	}
	child, err := sessionstore.LoadSession(segment2)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(child, segment2); err != nil {
		t.Fatal(err)
	}
	if got := c.continuationRecall("handoff limit"); !strings.Contains(got, "ROLLOVER_LIMIT_4410") {
		t.Fatalf("camelCase identifier was not matched by sub-token query: %s", got)
	}
	if got := c.continuationRecall("rolloverHandoffBytes"); !strings.Contains(got, "ROLLOVER_LIMIT_4410") {
		t.Fatalf("exact camelCase identifier query did not match: %s", got)
	}
}

func TestContinuationAppendPartsStreamsExactRuneWindows(t *testing.T) {
	body := strings.Repeat("检x", 700)
	passage := continuationPassage{Session: "s", Segment: 1, Index: 0, Role: provider.RoleUser}
	docs := appendContinuationParts(nil, passage, body, []string{"x"})
	runes := []rune(body)
	var wantStarts []int
	for start := 0; start < len(runes); start += continuationPartRunes - continuationOverlap {
		wantStarts = append(wantStarts, start)
	}
	if len(docs) != len(wantStarts) {
		t.Fatalf("got %d windows, want %d", len(docs), len(wantStarts))
	}
	for i, doc := range docs {
		start := wantStarts[i]
		end := min(start+continuationPartRunes, len(runes))
		want := string(runes[start:end])
		if doc.passage.StartRune != start || doc.passage.Excerpt != want {
			t.Fatalf("window %d mismatch: start=%d wantStart=%d excerptBytes=%d wantBytes=%d",
				i, doc.passage.StartRune, start, len(doc.passage.Excerpt), len(want))
		}
	}
}

// The persistent inverted index must survive a fresh process and narrow the
// lookup to posting candidates while preserving identical recall output.
func TestContinuationRecallPersistentInvertedIndexReuse(t *testing.T) {
	c, _, _ := runTwoTurns(t)
	c.modelRef = "matrix-model"
	paths := seedContinuationMatrix(t, c, 4, strings.Repeat("unrelated filler paragraph. ", 4000), true)

	first := c.continuationRecall("SCOPE_002")
	a1 := c.LastContinuationRecall()
	if strings.Contains(first, "VALUE_002_Z9") == false || a1.CacheHit || a1.IndexHit {
		t.Fatalf("first recall should scan without cache/index: audit=%+v", a1)
	}
	second := c.continuationRecall("SCOPE_002")
	a2 := c.LastContinuationRecall()
	if second != first || !a2.CacheHit || !a2.IndexHit {
		t.Fatalf("second recall should use persistent inverted index: audit=%+v", a2)
	}
	matches, _ := filepath.Glob(filepath.Join(continuationIndexDir(), "*.idx"))
	if len(matches) == 0 {
		t.Fatal("persistent inverted index file was not written")
	}
	// Fresh process: drop both in-memory copies; disk lineage + disk index must
	// produce the same verified recall.
	c.storeContinuationLineage(nil)
	if c.continuationIndex != nil {
		t.Fatal("index memory was not cleared with lineage")
	}
	third := c.continuationRecall("SCOPE_002")
	a3 := c.LastContinuationRecall()
	if third != first || !a3.CacheHit || !a3.IndexHit {
		t.Fatalf("fresh-process recall should reuse disk index: audit=%+v", a3)
	}
	// A broken index must fail closed to the scan path, never to stale data.
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)/2] ^= 0xff
	if err := os.WriteFile(matches[0], raw, 0o600); err != nil {
		t.Fatal(err)
	}
	c.storeContinuationLineage(nil)
	c.storeContinuationIndex(nil)
	fallback := c.continuationRecall("SCOPE_002")
	a4 := c.LastContinuationRecall()
	if fallback != first || !a4.CacheHit || !a4.IndexHit {
		t.Fatalf("corrupt index should rebuild from verified cache: audit=%+v", a4)
	}
	// Ancestor edits invalidate cache and index together.
	changed, err := sessionstore.LoadSession(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	changed.Add(provider.Message{Role: provider.RoleUser, Content: "Root revision changed after rollover."})
	if err := changed.Save(paths[0]); err != nil {
		t.Fatal(err)
	}
	stale := c.continuationRecall("SCOPE_001")
	a5 := c.LastContinuationRecall()
	if a5.CacheHit || a5.IndexHit || !strings.Contains(stale, "not available") || strings.Contains(stale, "VALUE_001_Z9") {
		t.Fatalf("changed ancestor served from stale index: %s audit=%+v", stale, a5)
	}
}

func TestContinuationRecallPersistentConstraintLedger(t *testing.T) {
	c, _, _ := runTwoTurns(t)
	c.modelRef = "local-qwen-test"
	// Scattered requirement beyond the root anchor head (message 5) plus a
	// segment-2 requirement that must survive into segment 3.
	for i := 0; i < 4; i++ {
		c.executor.Session().Add(provider.Message{Role: provider.RoleUser, Content: fmt.Sprintf("普通记录 %d", i)})
		c.executor.Session().Add(provider.Message{Role: provider.RoleAssistant, Content: "收到"})
	}
	c.executor.Session().Add(provider.Message{Role: provider.RoleUser, Content: "长期约束：数据库迁移禁止删除审计字段 AUDIT_KEEP_7712。"})
	segment2, err := c.Rollover()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(store.SessionContinuationLedger(segment2)); err != nil {
		t.Fatalf("ledger sidecar not written: %v", err)
	}
	child, err := sessionstore.LoadSession(segment2)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(child, segment2); err != nil {
		t.Fatal(err)
	}
	got := c.continuationRecall("下一条普通任务怎么安排")
	if !strings.Contains(got, "AUDIT_KEEP_7712") || c.LastContinuationRecall().InjectedConstraints == 0 {
		t.Fatalf("durable constraint not injected without keyword match: %s audit=%+v", got, c.LastContinuationRecall())
	}
	c.executor.Session().Add(provider.Message{Role: provider.RoleUser, Content: "补充要求：必须始终保留幂等键 IDEMPOTENT_8821。"})
	segment3, err := c.Rollover()
	if err != nil {
		t.Fatal(err)
	}
	grandchild, err := sessionstore.LoadSession(segment3)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(grandchild, segment3); err != nil {
		t.Fatal(err)
	}
	got = c.continuationRecall("接下来做什么")
	if !strings.Contains(got, "AUDIT_KEEP_7712") || !strings.Contains(got, "IDEMPOTENT_8821") {
		t.Fatalf("ledger did not accumulate across segments: %s", got)
	}
}
