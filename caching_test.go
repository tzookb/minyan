package minyan

import (
	"testing"

	"github.com/zendev-sh/goai/provider"
)

func text(role provider.Role, s string) provider.Message {
	return provider.Message{Role: role, Content: []provider.Part{{Type: provider.PartText, Text: s}}}
}

func marked(msgs []provider.Message) []int {
	var out []int
	for i, m := range msgs {
		for _, p := range m.Content {
			if p.CacheControl != "" {
				out = append(out, i)
			}
		}
	}
	return out
}

func TestCacheBreakpointsMarksRequestEndAndPreviousRequestEnd(t *testing.T) {
	msgs := []provider.Message{
		text(provider.RoleUser, "q1"),
		{Role: provider.RoleAssistant, Content: []provider.Part{{Type: provider.PartToolCall, ToolCallID: "a", ToolName: "x"}}},
		{Role: provider.RoleTool, Content: []provider.Part{{Type: provider.PartToolResult, ToolCallID: "a", ToolOutput: "r"}}},
		text(provider.RoleAssistant, "answer"),
		text(provider.RoleUser, "q2"),
	}
	out := CacheBreakpoints(msgs, "1h")
	if got := marked(out); len(got) != 2 || got[0] != 2 || got[1] != 4 {
		t.Fatalf("marked %v, want [2 4]", got)
	}
	if out[4].Content[0].CacheControlTTL != "1h" {
		t.Fatalf("ttl %q", out[4].Content[0].CacheControlTTL)
	}
	if len(marked(msgs)) != 0 {
		t.Fatal("input was modified")
	}
}

func TestCacheBreakpointsFirstRequest(t *testing.T) {
	out := CacheBreakpoints([]provider.Message{text(provider.RoleUser, "q")}, "")
	if got := marked(out); len(got) != 1 || got[0] != 0 {
		t.Fatalf("marked %v", got)
	}
}

func TestCacheBreakpointsRespectsLimit(t *testing.T) {
	msgs := []provider.Message{text(provider.RoleUser, "a"), text(provider.RoleAssistant, "b"), text(provider.RoleUser, "c")}
	msgs[0].Content[0].CacheControl = "ephemeral"
	msgs[1].Content[0].CacheControl = "ephemeral"
	out := CacheBreakpoints(msgs, "")
	if got := marked(out); len(got) != 3 || got[2] != 2 {
		t.Fatalf("marked %v, want the two existing ones and the last message", got)
	}
}

func TestCacheBreakpointsSkipsThinkingAndCopiesResultBlock(t *testing.T) {
	rb := map[string]any{"type": "tool_search_tool_result"}
	msgs := []provider.Message{{Role: provider.RoleAssistant, Content: []provider.Part{
		{Type: provider.PartToolCall, ToolCallID: "srvtoolu_1", ProviderOptions: map[string]any{"resultBlock": rb}},
		{Type: provider.PartReasoning, Text: "hmm"},
	}}}
	out := CacheBreakpoints(msgs, "")
	if out[0].Content[0].CacheControl == "" || out[0].Content[1].CacheControl != "" {
		t.Fatalf("got %+v", out[0].Content)
	}
	if out[0].Content[0].ProviderOptions["resultBlock"].(map[string]any)["type"] != "tool_search_tool_result" {
		t.Fatal("result block lost")
	}
	out[0].Content[0].ProviderOptions["resultBlock"].(map[string]any)["cache_control"] = 1
	if _, ok := rb["cache_control"]; ok {
		t.Fatal("stored result block shared with the request")
	}
}
