package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
)

func call(name, args string) minyan.Message {
	return minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopToolUse, Content: minyan.Parts{
		{Type: provider.PartToolCall, ToolCallID: name, ToolName: name, ToolInput: json.RawMessage(args)}}}
}

// The user says one thing, and the agent speaks up by itself when the writer is done.
func TestAgentSpeaksUp(t *testing.T) {
	model := func(_ context.Context, _ minyan.Model, req minyan.StreamRequest, _ func(minyan.StreamEvent)) minyan.Message {
		last := req.Messages[len(req.Messages)-1].Content[0]
		text := last.Text + last.ToolOutput
		switch {
		case len(req.Tools) == 0:
			return minyan.Assistant("Drip, drop.")
		case text == "a story":
			return call("send_to_subagent", `{"message":"a story about rain"}`)
		case strings.Contains(text, "check_subagent"):
			_, id, _ := strings.Cut(text, "\n- ")
			id, _, _ = strings.Cut(id, " ")
			return call("check_subagent", `{"conversation_id":"`+id+`"}`)
		case strings.Contains(text, "Drip, drop."):
			return minyan.Assistant("Here it is: Drip, drop.")
		}
		return minyan.Assistant("A writer is on it.")
	}
	a, subs, done := newChat(minyan.Define(anthropic.Chat("test")).With(func(o *minyan.Options) { o.Loop.Stream = model }))
	defer subs.Close()

	lines := make(chan string)
	a.Subscribe(func(e minyan.Event) {
		if e.Type == minyan.EventMessageEnd && strings.HasPrefix(e.Message.Text(), "Here it is") {
			close(lines) // the user leaves
		}
	})
	go func() { lines <- "a story" }()
	chat(t.Context(), a, subs, lines, done)
}
