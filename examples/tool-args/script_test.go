package main

import (
	"context"
	"encoding/json"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
)

// call is one tool call the scripted model makes.
type call struct{ name, args string }

// scriptedModel returns a StreamFn that makes the given tool calls in its first reply and
// then answers "done", so tests run the real loop without an API key.
func scriptedModel(calls ...call) minyan.StreamFn {
	n := 0
	return func(ctx context.Context, _ provider.LanguageModel, _ minyan.StreamRequest, _ func(minyan.StreamEvent)) minyan.Message {
		n++
		if n == 1 {
			m := minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopToolUse}
			for i, c := range calls {
				m.Content = append(m.Content, provider.Part{Type: provider.PartToolCall,
					ToolCallID: string(rune('a' + i)), ToolName: c.name, ToolInput: json.RawMessage(c.args)})
			}
			return m
		}
		return minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopStop,
			Content: []provider.Part{{Type: provider.PartText, Text: "done"}}}
	}
}

// toolResults returns the tool result messages from a transcript, in order.
func toolResults(msgs []minyan.Message) []minyan.Message {
	var out []minyan.Message
	for _, m := range msgs {
		if m.Role == minyan.RoleToolResult {
			out = append(out, m)
		}
	}
	return out
}
