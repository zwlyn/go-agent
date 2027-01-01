package delegation

import (
	"strings"
	"testing"
	"unicode/utf8"

	"reasonix/internal/contract/provider"
)

func TestForkContextBlockCarriesPlainDialogueAndLabelsEvidence(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.RoleSystem, Content: "sys"},
		{Role: provider.RoleUser, Content: "重构 pkg/api，保持兼容"},
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "t1", Name: "read_file", Arguments: `{}`}}, Content: "先读代码"},
		{Role: provider.RoleTool, Content: "file body"},
		{Role: provider.RoleAssistant, Content: "现状是 handler 直接调用 db。"},
		{Role: provider.RoleUser, Content: "Host verification check before finishing: ...", HostAuthored: true},
		{Role: provider.RoleUser, HostAuthored: true, Content: RenderConstraintsForTest()},
	}
	block, _ := ForkContextBlock(msgs)
	for _, want := range []string{"<" + ForkContextTag + ">", "not new instructions", "User: 重构 pkg/api", "Assistant: 现状是 handler", "task-constraints"} {
		if !strings.Contains(block, want) {
			t.Fatalf("fork block missing %q:\n%s", want, block)
		}
	}
	for _, unwanted := range []string{"先读代码", "file body", "Host verification check"} {
		if strings.Contains(block, unwanted) {
			t.Fatalf("fork block leaked %q:\n%s", unwanted, block)
		}
	}
}

func RenderConstraintsForTest() string {
	return "<task-constraints>\n- 保持兼容\n</task-constraints>"
}

func TestForkContextBlockStaysBoundedToTail(t *testing.T) {
	msgs := []provider.Message{}
	for i := 0; i < 30; i++ {
		msgs = append(msgs,
			provider.Message{Role: provider.RoleUser, Content: strings.Repeat("u", 1800)},
			provider.Message{Role: provider.RoleAssistant, Content: strings.Repeat("a", 1800)},
		)
	}
	msgs = append(msgs, provider.Message{Role: provider.RoleUser, Content: "LATEST-MARKER"})
	block, total := ForkContextBlock(msgs)
	if total > ForkTailBudget {
		t.Fatalf("fork block bytes = %d, want <= %d", total, ForkTailBudget)
	}
	if !strings.Contains(block, "LATEST-MARKER") || strings.Contains(block, strings.Repeat("u", 100)+"...") && false {
		t.Fatalf("fork block dropped newest message")
	}
	if strings.Count(block, "User: ") > 20 {
		t.Fatalf("fork block did not trim old messages: %d users", strings.Count(block, "User: "))
	}
}

func TestSpawnSchemaAdvertisesForkContext(t *testing.T) {
	schema := string((&Spawner{}).Schema())
	if !strings.Contains(schema, `"context"`) || !strings.Contains(schema, `"fork"`) {
		t.Fatalf("spawn_agents schema missing context/fork:\n%s", schema)
	}
}

func TestForkContextBlockByteBudgetWithCJKAndValidUTF8(t *testing.T) {
	msgs := []provider.Message{}
	for i := 0; i < 10; i++ {
		msgs = append(msgs,
			provider.Message{Role: provider.RoleUser, Content: strings.Repeat("长", 1800)},
			provider.Message{Role: provider.RoleAssistant, Content: strings.Repeat("答", 1800)},
		)
	}
	msgs = append(msgs, provider.Message{Role: provider.RoleUser, Content: "LATEST-MARKER"})
	block, total := ForkContextBlock(msgs)
	if total > ForkTailBudget || len(block) > ForkTailBudget {
		t.Fatalf("fork block = %d bytes (reported %d), want <= %d", len(block), total, ForkTailBudget)
	}
	if !utf8.ValidString(block) {
		t.Fatal("fork block is not valid UTF-8")
	}
	if !strings.Contains(block, "LATEST-MARKER") {
		t.Fatalf("fork block dropped newest message:\n%.400s", block)
	}
	if strings.Count(block, "User: ") >= 10 {
		t.Fatalf("CJK history was not trimmed to byte budget: %d users", strings.Count(block, "User: "))
	}
}
