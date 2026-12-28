package main

import (
	"context"
	"strings"
	"testing"

	"github.com/tzookb/pi-go/agent"
)

func TestToolsShareStore(t *testing.T) {
	store := &NoteStore{}
	tools := []agent.Tool{AddNoteTool(store), ListNotesTool(store)}

	run := func(calls ...call) []agent.Message {
		out := agent.RunLoop(context.Background(), []agent.Message{agent.UserText("go")},
			&agent.Context{Tools: tools}, agent.LoopConfig{Stream: scriptedModel(calls...), ToolExecution: agent.Sequential}, nil)
		return toolResults(out)
	}

	if got := run(call{"list_notes", `{}`})[0].Text(); got != "No notes yet." {
		t.Errorf("empty list = %q", got)
	}
	run(call{"add_note", `{"text":"buy milk"}`}, call{"add_note", `{"text":"call the bank"}`})
	got := run(call{"list_notes", `{}`})[0].Text()
	if !strings.Contains(got, "1. buy milk") || !strings.Contains(got, "2. call the bank") {
		t.Errorf("list = %q", got)
	}
	if n := len(store.All()); n != 2 {
		t.Errorf("app sees %d notes in the store, want 2", n)
	}
}
