package openai

import (
	"encoding/json"
	"strings"
	"testing"

	"reasonix/internal/contract/provider"
)

func relayClient(t *testing.T, extra map[string]any) *client {
	t.Helper()
	p, err := New(provider.Config{
		Name:    "relay",
		BaseURL: "https://relay.example.com/v1",
		Model:   "deepseek-v3.2",
		APIKey:  "test",
		Extra:   extra,
	})
	if err != nil {
		t.Fatalf("New relay: %v", err)
	}
	c, ok := p.(*client)
	if !ok {
		t.Fatalf("New returned %T, want *client", p)
	}
	return c
}

func toolCallTurn(reasoning string) []provider.Message {
	return []provider.Message{
		{Role: provider.RoleUser, Content: "count the go files"},
		{
			Role:             provider.RoleAssistant,
			ReasoningContent: reasoning,
			ToolCalls:        []provider.ToolCall{{ID: "c1", Name: "bash", Arguments: `{"command":"ls"}`}},
		},
		{Role: provider.RoleTool, Content: "14", ToolCallID: "c1", Name: "bash"},
	}
}

// A relay is undeclared by construction: its host is nobody's vendor and its
// model id is a name the operator chose. With no protocol declared the
// thinking round-trip does not happen.
func TestRelayWithoutDeclaredProtocolDropsReasoning(t *testing.T) {
	c := relayClient(t, nil)
	req := c.buildRequest(provider.Request{Messages: toolCallTurn("CHAIN-OF-THOUGHT")})

	body, err := json.Marshal(req.Messages)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(body), "reasoning_content") {
		t.Errorf("an undeclared endpoint must not be sent reasoning_content: %s", body)
	}
}

// Declaring the protocol is the whole fix on the user's side, so the declared
// relay must produce the same bytes the official host gets.
func TestRelayWithDeclaredDeepSeekProtocolReplaysReasoning(t *testing.T) {
	c := relayClient(t, map[string]any{"reasoning_protocol": "deepseek"})
	req := c.buildRequest(provider.Request{Messages: toolCallTurn("CHAIN-OF-THOUGHT")})

	body, err := json.Marshal(req.Messages)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(body), "CHAIN-OF-THOUGHT") {
		t.Errorf("declared DeepSeek relay must round-trip reasoning_content: %s", body)
	}
}

// DeepSeek's documented contract requires reasoning_content on every historical
// assistant turn once the request carries tools, including turns that only
// produced a visible answer. A request without tools keeps omitting it so
// ordinary chat stays cache/cost identical.
func TestDeepSeekReplaysReasoningOnAllAssistantTurnsWithTools(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.RoleUser, Content: "first"},
		{Role: provider.RoleAssistant, Content: "answer", ReasoningContent: "PLAIN-CHAIN"},
		{Role: provider.RoleUser, Content: "follow up"},
		{Role: provider.RoleAssistant, Content: "", ReasoningContent: "EMPTY-TURN-CHAIN"},
	}
	tools := []provider.ToolSchema{{Name: "bash", Parameters: json.RawMessage(`{"type":"object"}`)}}

	t.Run("thinking on and tools present", func(t *testing.T) {
		c := &client{model: "deepseek-v4", deepseek: true}
		req := c.buildRequest(provider.Request{Messages: msgs, Tools: tools})
		marshal := func(v any) string {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			return string(b)
		}
		body := marshal(req.Messages)
		if strings.Count(body, `"reasoning_content"`) != 2 {
			t.Fatalf("want reasoning_content on both assistant turns: %s", body)
		}
		var decoded []map[string]any
		if err := json.Unmarshal([]byte(marshal(req.Messages)), &decoded); err != nil {
			t.Fatalf("unmarshal messages: %v", err)
		}
		if decoded[1]["reasoning_content"] != "PLAIN-CHAIN" || decoded[3]["reasoning_content"] != "EMPTY-TURN-CHAIN" {
			t.Fatalf("reasoning_content values = %v / %v", decoded[1]["reasoning_content"], decoded[3]["reasoning_content"])
		}
	})

	t.Run("no tools keeps plain turns bare", func(t *testing.T) {
		c := &client{model: "deepseek-v4", deepseek: true}
		req := c.buildRequest(provider.Request{Messages: msgs})
		b, _ := json.Marshal(req.Messages)
		if strings.Contains(string(b), "reasoning_content") {
			t.Fatalf("no-tools request must omit plain-turn reasoning_content: %s", b)
		}
	})

	t.Run("thinking disabled omits the key even with tools", func(t *testing.T) {
		c := &client{model: "deepseek-v4", deepseek: true, thinkingType: "disabled"}
		req := c.buildRequest(provider.Request{Messages: msgs, Tools: tools})
		b, _ := json.Marshal(req.Messages)
		if strings.Contains(string(b), "reasoning_content") {
			t.Fatalf("thinking-disabled request must omit reasoning_content: %s", b)
		}
	})
}
