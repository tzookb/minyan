package main

import (
	"context"
	"encoding/json"

	"github.com/tzookb/pi-go/agent"
	"github.com/zendev-sh/goai/provider"
)

// call is one tool call the scripted model makes.
type call struct{ name, args string }

// scriptedModel returns a StreamFn that makes the given tool calls in its first reply and
// then answers "done", so tests run the real loop without an API key.
func scriptedModel(calls ...call) agent.StreamFn {
	n := 0
	return func(ctx context.Context, _ provider.LanguageModel, _ agent.StreamRequest, _ func(agent.StreamEvent)) agent.Message {
		n++
		if n == 1 {
			m := agent.Message{Role: agent.RoleAssistant, StopReason: agent.StopToolUse}
			for i, c := range calls {
				m.Content = append(m.Content, provider.Part{Type: provider.PartToolCall,
					ToolCallID: string(rune('a' + i)), ToolName: c.name, ToolInput: json.RawMessage(c.args)})
			}
			return m
		}
		return agent.Message{Role: agent.RoleAssistant, StopReason: agent.StopStop,
			Content: []provider.Part{{Type: provider.PartText, Text: "done"}}}
	}
}

// toolResults returns the tool result messages from a transcript, in order.
func toolResults(msgs []agent.Message) []agent.Message {
	var out []agent.Message
	for _, m := range msgs {
		if m.Role == agent.RoleToolResult {
			out = append(out, m)
		}
	}
	return out
}
