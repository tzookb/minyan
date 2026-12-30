package main

import (
	"context"
	"strings"
	"testing"

	"github.com/tzookb/minyan"
)

func TestToolsShareStore(t *testing.T) {
	store := &NoteStore{}
	tools := []minyan.Tool{AddNoteTool(store), ListNotesTool(store)}

	run := func(calls ...call) []minyan.Message {
		out := minyan.RunLoop(context.Background(), []minyan.Message{minyan.User("go")},
			&minyan.Context{Tools: tools}, minyan.LoopConfig{Stream: scriptedModel(calls...), ToolExecution: minyan.Sequential}, nil)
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
