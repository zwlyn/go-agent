package control

import (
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
