package control

import (
	"fmt"
	"strings"
	"testing"

	"reasonix/internal/contract/provider"
	"reasonix/internal/state/sessionstore"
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
	if strings.Contains(got, "Host continuity handoff") || len(c.continuationRecall("库存交接已签订协议")) > continuationRecallBytes {
		t.Fatalf("synthetic or excessive evidence: %q", got)
	}
	c.modelRef = "cloud-test"
	if got := c.continuationRecall("库存交接"); got != "" {
		t.Fatalf("history automatically transferred after model change: %q", got)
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
