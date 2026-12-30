// Command tool-args shows a tool that takes arguments.
//
// NewTool turns the argument struct into a JSON Schema. The loop validates every call against it
// before your function runs, so there is no need to check types, required fields, enum values or
// unknown properties again. A call that fails validation never reaches your function: the model
// gets the validation error back as the tool result and can retry.
//
// The validator checks type, required, enum, properties, items and additionalProperties. It
// does not check keywords like minimum or minLength, so check those in your function.
//
//	ANTHROPIC_API_KEY=... go run ./examples/tool-args
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync/atomic"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/examples/internal/trace"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// TicketArgs are the tool's arguments. Fields are required unless they are pointers or omitempty.
type TicketArgs struct {
	Title    string   `json:"title" desc:"Short summary of the problem"`
	Priority string   `json:"priority" enum:"low,medium,high" desc:"How urgent the ticket is"`
	Tags     []string `json:"tags,omitempty" desc:"Optional labels, e.g. billing, login"`
	// A pointer, because 0 is a valid value and differs from a missing one.
	DueInDays *int `json:"dueInDays,omitempty" desc:"Optional: days until the ticket is due, 0 or more"`
}

// Ticket is what the tool creates. It is returned as Details, so UIs and AfterToolCall hooks
// get structured data while the model reads the text content.
type Ticket struct {
	ID int `json:"id"`
	TicketArgs
}

func CreateTicketTool() minyan.Tool {
	// Tools can run in parallel, so shared state must be safe for concurrent use.
	var nextID atomic.Int64
	nextID.Store(99)
	t := minyan.NewTool("create_ticket", "Create a support ticket. Returns the new ticket's ID.",
		func(ctx context.Context, a TicketArgs) (minyan.ToolResult, error) {
			// Rules the validator does not check belong here. The model sees the error and
			// can fix the call.
			if a.DueInDays != nil && *a.DueInDays < 0 {
				return minyan.ToolResult{}, errors.New("dueInDays must be 0 or more")
			}
			if a.Priority == "high" && a.DueInDays == nil {
				return minyan.ToolResult{}, errors.New("high priority tickets need dueInDays")
			}

			t := Ticket{ID: int(nextID.Add(1)), TicketArgs: a}
			text := fmt.Sprintf("Created ticket #%d (%s): %s", t.ID, t.Priority, t.Title)
			if len(t.Tags) > 0 {
				text += " [" + strings.Join(t.Tags, ", ") + "]"
			}
			return minyan.TextResult(text, t), nil
		})
	// Everything else on minyan.Tool is optional and set on the result.
	t.Label = "Create ticket"
	t.PromptSnippet = "Create support tickets"
	return t
}

func main() {
	a := minyan.New(minyan.Options{
		Model:        anthropic.Chat("claude-opus-5-5"),
		SystemPrompt: "You are a support assistant. File tickets with create_ticket.",
		Tools:        []minyan.Tool{CreateTicketTool()},
	})
	a.Subscribe(trace.Print)

	_, err := a.Prompt(context.Background(),
		"Customers can't log in since the last deploy, it's urgent, fix within 2 days. "+
			"Also file a low priority one about a typo on the pricing page.")
	if err != nil {
		log.Fatal(err)
	}
}
