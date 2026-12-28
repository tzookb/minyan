// Command tool-args shows a tool that takes arguments.
//
// Parameters is a JSON Schema. The loop validates every call against it before Execute runs,
// so Execute can decode straight into a struct without checking types, required fields, enum
// values or unknown properties again. A call that fails validation never reaches Execute: the
// model gets the validation error back as the tool result and can retry.
//
// The validator checks type, required, enum, properties, items and additionalProperties. It
// does not check keywords like minimum or minLength, so check those in Execute.
//
//	ANTHROPIC_API_KEY=... go run ./examples/tool-args
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync/atomic"

	"github.com/tzookb/pi-go/agent"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// TicketArgs mirrors the tool's JSON Schema below.
type TicketArgs struct {
	Title     string   `json:"title"`
	Priority  string   `json:"priority"`
	Tags      []string `json:"tags"`
	DueInDays *int     `json:"dueInDays"` // pointer: optional, and 0 is a valid value
}

// Ticket is what the tool creates. It is returned as Details, so UIs and AfterToolCall hooks
// get structured data while the model reads the text content.
type Ticket struct {
	ID int `json:"id"`
	TicketArgs
}

func CreateTicketTool() agent.Tool {
	// Tools can run in parallel, so shared state must be safe for concurrent use.
	var nextID atomic.Int64
	nextID.Store(99)
	return agent.Tool{
		Name:          "create_ticket",
		Label:         "Create ticket",
		Description:   "Create a support ticket. Returns the new ticket's ID.",
		PromptSnippet: "Create support tickets",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"title":     {"type": "string", "description": "Short summary of the problem"},
				"priority":  {"type": "string", "enum": ["low", "medium", "high"], "description": "How urgent the ticket is"},
				"tags":      {"type": "array", "items": {"type": "string"}, "description": "Optional labels, e.g. billing, login"},
				"dueInDays": {"type": "integer", "description": "Optional: days until the ticket is due, 0 or more"}
			},
			"required": ["title", "priority"],
			"additionalProperties": false
		}`),
		Execute: func(ctx context.Context, _ string, raw json.RawMessage, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			var a TicketArgs
			if err := json.Unmarshal(raw, &a); err != nil {
				return agent.ToolResult{}, err
			}
			// Rules the validator does not check belong here. Report them with IsError so the
			// model sees what went wrong and can fix the call.
			if a.DueInDays != nil && *a.DueInDays < 0 {
				return invalid("dueInDays must be 0 or more"), nil
			}
			if a.Priority == "high" && a.DueInDays == nil {
				return invalid("high priority tickets need dueInDays"), nil
			}

			t := Ticket{ID: int(nextID.Add(1)), TicketArgs: a}
			text := fmt.Sprintf("Created ticket #%d (%s): %s", t.ID, t.Priority, t.Title)
			if len(t.Tags) > 0 {
				text += " [" + strings.Join(t.Tags, ", ") + "]"
			}
			return agent.TextResult(text, t), nil
		},
	}
}

func invalid(msg string) agent.ToolResult {
	r := agent.TextResult(msg, nil)
	r.IsError = true
	return r
}

func main() {
	a := agent.New(agent.Options{
		Model:        anthropic.Chat("claude-opus-5-5"),
		SystemPrompt: "You are a support assistant. File tickets with create_ticket.",
		Tools:        []agent.Tool{CreateTicketTool()},
	})
	a.Subscribe(printEvents)

	err := a.Prompt(context.Background(), agent.UserText(
		"Customers can't log in since the last deploy, it's urgent, fix within 2 days. "+
			"Also file a low priority one about a typo on the pricing page."))
	if err != nil {
		log.Fatal(err)
	}
	if msg := a.LastError(); msg != "" {
		log.Fatal(msg)
	}
}

func printEvents(e agent.Event) {
	switch e.Type {
	case agent.EventMessageUpdate:
		if e.AssistantEvent != nil && e.AssistantEvent.Type == "text_delta" {
			fmt.Print(e.AssistantEvent.Delta)
		}
	case agent.EventToolExecutionStart:
		fmt.Printf("\n[tool] %s %s\n", e.ToolName, e.Args)
	case agent.EventToolExecutionEnd:
		if e.Result != nil {
			fmt.Printf("[result] %s\n", agent.Message{Content: e.Result.Content}.Text())
		}
	case agent.EventAgentEnd:
		fmt.Println()
	}
}
