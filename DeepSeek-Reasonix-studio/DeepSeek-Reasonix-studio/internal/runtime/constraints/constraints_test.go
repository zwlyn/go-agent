package constraints

import (
	"strings"
	"testing"

	"reasonix/internal/contract/provider"
)

func TestExtractKeepsExplicitConstraintsAndDropsQuestions(t *testing.T) {
	got := Extract("请只改 internal/api 目录，不要修改 public 签名；能不能顺便重构？记得保持兼容 v1。")
	joined := strings.Join(got, "\n")
	for _, want := range []string{"只改 internal/api 目录", "不要修改 public 签名", "保持兼容 v1"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("Extract missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "能不能") {
		t.Fatalf("question leaked into constraints:\n%s", joined)
	}
}

func TestFromMessagesSupersedesOlderRuleAboutSameObject(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.RoleUser, Content: "不要修改 README 文档"},
		{Role: provider.RoleUser, Content: "不要改动 README 文档"},
	}
	got := FromMessages(msgs)
	if len(got) != 1 || !strings.Contains(got[0], "不要改动 README") {
		t.Fatalf("ledger = %q, want only the newest prohibition about README", got)
	}
}

func TestFromMessagesCarriesHandoffBlockAcrossRollover(t *testing.T) {
	block := Render([]string{"必须保持 API 兼容", "不要改 public 签名"})
	msgs := []provider.Message{
		{Role: provider.RoleUser, HostAuthored: true, Content: "Host continuity handoff.\n\n" + block},
		{Role: provider.RoleUser, Content: "继续，另外禁止提交到 main"},
	}
	got := FromMessages(msgs)
	joined := strings.Join(got, "\n")
	for _, want := range []string{"必须保持 API 兼容", "不要改 public 签名", "禁止提交到 main"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("carried ledger missing %q:\n%s", want, joined)
		}
	}
}

func TestPreferencesBecomeCandidatesAndLedgerEntries(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.RoleUser, Content: "以后都用简短中文回复"},
		{Role: provider.RoleAssistant, Content: "好的"},
		{Role: provider.RoleUser, Content: "这个函数是干嘛的？"},
	}
	prefs := Preferences(msgs)
	if len(prefs) != 1 || !strings.Contains(prefs[0], "以后都用简短中文回复") {
		t.Fatalf("preferences = %q", prefs)
	}
	if block := RenderPreferenceCandidates(prefs); !strings.Contains(block, "<memory-candidates>") || !strings.Contains(block, "not saved") {
		t.Fatalf("candidate block = %s", block)
	}
	if entries := FromMessages(msgs); len(entries) != 1 || !strings.Contains(entries[0], "以后都用简短中文回复") {
		t.Fatalf("ledger = %q, want durable preference as standing rule", entries)
	}
}

func TestExtractSkipsQuestionsEvenWithoutQuestionWords(t *testing.T) {
	for _, q := range []string{"不要修改 README 文档吗？", "可以改这个文件吗?", "必须保留兼容吗？"} {
		if got := Extract(q); len(got) != 0 {
			t.Fatalf("Extract(%q) = %q, want no constraint for a question", q, got)
		}
	}
	got := Extract("不要改 README 吗？\n必须保留 v1 兼容。")
	if len(got) != 1 || !strings.Contains(got[0], "保留 v1 兼容") {
		t.Fatalf("mixed question/constraint = %q, want only the constraint", got)
	}
}

func TestBlockWithMessageSupersedesOlderRuleAboutSameObject(t *testing.T) {
	msgs := []provider.Message{{Role: provider.RoleUser, Content: "不要修改 README 文档"}}
	block := BlockWithMessage(msgs, "不要改动 README 文档")
	if strings.Contains(block, "修改 README") {
		t.Fatalf("live constraint must supersede the older rule about README:\n%s", block)
	}
	if !strings.Contains(block, "不要改动 README 文档") || strings.Count(block, "\n- ") != 1 {
		t.Fatalf("block = %s, want only the newest README rule", block)
	}
}

func TestExtractPermissionSupersedesProhibitionForSameFile(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.RoleUser, Content: "项目约束：不要修改 config.yaml，其他文件可以改。先记住，直接回复已记住。"},
		{Role: provider.RoleUser, Content: "修正刚才的约束：现在允许修改 config.yaml了。另外不要改动 other.txt，其他文件都可以改。直接回复已更新约束，不要改任何文件。"},
	}
	got := FromMessages(msgs)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "不要修改 config.yaml") {
		t.Fatalf("old prohibition survived positive permission:\n%s", joined)
	}
	if !strings.Contains(joined, "现在允许修改 config.yaml") {
		t.Fatalf("positive permission missing:\n%s", joined)
	}
	if !strings.Contains(joined, "不要改动 other.txt") {
		t.Fatalf("new prohibition missing:\n%s", joined)
	}
	if strings.Contains(joined, "直接回复") || strings.Contains(joined, "不要改任何文件") {
		t.Fatalf("meta reply instruction leaked into standing constraints:\n%s", joined)
	}
	// The live-message path uses the same supersede rule.
	block := BlockWithMessage(msgs[:1], "现在允许修改 config.yaml了。")
	if strings.Contains(block, "不要修改 config.yaml") || !strings.Contains(block, "现在允许修改 config.yaml") {
		t.Fatalf("live permission did not supersede prohibition:\n%s", block)
	}
}
