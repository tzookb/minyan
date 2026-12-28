// Command tool-deps shows how to give tools app-wide dependencies: a database, an HTTP
// client, config, a logger.
//
// Pass them to the function that builds the tool and capture them in the Execute closure.
// The compiler checks the types and nothing is looked up at run time. Several tools can share
// one dependency, as add_note and list_notes share the store here.
//
//	ANTHROPIC_API_KEY=... go run ./examples/tool-deps
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"

	"github.com/tzookb/pi-go/agent"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// NoteStore stands in for a real database. Tools can run in parallel, so it must be safe for
// concurrent use.
type NoteStore struct {
	mu    sync.Mutex
	notes []string
}

func (s *NoteStore) Add(text string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notes = append(s.notes, text)
	return len(s.notes)
}

func (s *NoteStore) All() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.notes...)
}

func AddNoteTool(store *NoteStore) agent.Tool {
	return agent.Tool{
		Name:        "add_note",
		Description: "Save a note.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
		Execute: func(ctx context.Context, _ string, raw json.RawMessage, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			var a struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return agent.ToolResult{}, err
			}
			n := store.Add(a.Text)
			return agent.TextResult(fmt.Sprintf("Saved note #%d", n), nil), nil
		},
	}
}

func ListNotesTool(store *NoteStore) agent.Tool {
	return agent.Tool{
		Name:        "list_notes",
		Description: "List all saved notes.",
		Parameters:  json.RawMessage(`{"type":"object"}`),
		Execute: func(ctx context.Context, _ string, _ json.RawMessage, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			notes := store.All()
			if len(notes) == 0 {
				return agent.TextResult("No notes yet.", nil), nil
			}
			var b strings.Builder
			for i, n := range notes {
				fmt.Fprintf(&b, "%d. %s\n", i+1, n)
			}
			return agent.TextResult(b.String(), notes), nil
		},
	}
}

func main() {
	store := &NoteStore{} // in a real app: opened once at startup, e.g. sql.Open(...)

	a := agent.New(agent.Options{
		Model:        anthropic.Chat("claude-opus-5-5"),
		SystemPrompt: "You keep notes for the user with add_note and list_notes.",
		Tools:        []agent.Tool{AddNoteTool(store), ListNotesTool(store)},
	})
	a.Subscribe(func(e agent.Event) {
		switch e.Type {
		case agent.EventMessageUpdate:
			if e.AssistantEvent != nil && e.AssistantEvent.Type == "text_delta" {
				fmt.Print(e.AssistantEvent.Delta)
			}
		case agent.EventToolExecutionStart:
			fmt.Printf("\n[tool] %s %s\n", e.ToolName, e.Args)
		case agent.EventAgentEnd:
			fmt.Println()
		}
	})

	if err := a.Prompt(context.Background(), agent.UserText("Remember to buy milk and to call the bank, then show me my notes.")); err != nil {
		log.Fatal(err)
	}
	if msg := a.LastError(); msg != "" {
		log.Fatal(msg)
	}

	// The app can read the same store directly.
	fmt.Println("store holds:", store.All())
}
