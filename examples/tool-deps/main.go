// Command tool-deps shows how to give tools app-wide dependencies: a database, an HTTP
// client, config, a logger.
//
// Pass them to the function that builds the tool and capture them in its closure.
// The compiler checks the types and nothing is looked up at run time. Several tools can share
// one dependency, as add_note and list_notes share the store here.
//
//	ANTHROPIC_API_KEY=... go run ./examples/tool-deps
package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/examples/internal/trace"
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

type AddNoteArgs struct {
	Text string `json:"text"`
}

func AddNoteTool(store *NoteStore) minyan.Tool {
	return minyan.NewTool("add_note", "Save a note.",
		func(ctx context.Context, a AddNoteArgs) (string, error) {
			return fmt.Sprintf("Saved note #%d", store.Add(a.Text)), nil
		})
}

func ListNotesTool(store *NoteStore) minyan.Tool {
	return minyan.NewTool("list_notes", "List all saved notes.",
		func(ctx context.Context, _ struct{}) (minyan.ToolResult, error) {
			notes := store.All()
			if len(notes) == 0 {
				return minyan.TextResult("No notes yet.", nil), nil
			}
			var b strings.Builder
			for i, n := range notes {
				fmt.Fprintf(&b, "%d. %s\n", i+1, n)
			}
			return minyan.TextResult(b.String(), notes), nil
		})
}

func main() {
	store := &NoteStore{} // in a real app: opened once at startup, e.g. sql.Open(...)

	a := minyan.New(minyan.Options{
		Model:        anthropic.Chat("claude-opus-5-6"),
		SystemPrompt: "You keep notes for the user with add_note and list_notes.",
		Tools:        []minyan.Tool{AddNoteTool(store), ListNotesTool(store)},
	})
	a.Subscribe(trace.Print)

	if _, err := a.Prompt(context.Background(), "Remember to buy milk and to call the bank, then show me my notes."); err != nil {
		log.Fatal(err)
	}

	// The app can read the same store directly.
	fmt.Println("store holds:", store.All())
}
