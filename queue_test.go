package minyan

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func roles(msgs []Message) string {
	out := ""
	for _, m := range msgs {
		out += string(m.Role) + ":" + m.Text() + "\n"
	}
	return out
}

// Messages sent while the last reply is being written are answered in the same run.
func TestMessagesDuringTheFinalReply(t *testing.T) {
	s := &scripted{replies: []Message{say("one"), say("two"), say("three")}}
	a := New(Options{Model: fakeModel{}, Loop: LoopConfig{Stream: s.fn}})
	for e, err := range a.Stream(context.Background(), "go") {
		if err != nil {
			t.Fatal(err)
		}
		if e.TextDelta() == "one" {
			a.FollowUp("later")
			a.Steer("now")
		}
	}
	want := "user:go\nassistant:one\nuser:now\nassistant:two\nuser:later\nassistant:three\n"
	if got := roles(a.Messages()); got != want {
		t.Fatalf("got\n%swant\n%s", got, want)
	}
}

// An aborted run leaves queued messages alone: it could only add them without an answer.
func TestAbortKeepsQueuedMessages(t *testing.T) {
	var a *Agent
	interrupt := Tool{Name: "work", Parameters: json.RawMessage(`{"type":"object"}`),
		Execute: func(context.Context, string, json.RawMessage, func(ToolResult)) (ToolResult, error) {
			a.Abort()
			a.Steer("do this instead")
			return TextResult("stopped", nil), nil
		}}
	s := &scripted{replies: []Message{
		{Content: Parts{toolCall("1", "work", `{}`)}, StopReason: StopToolUse},
		{}, // the aborted call
		say("doing that"),
	}}
	a = New(Options{Model: fakeModel{}, Tools: []Tool{interrupt}, Loop: LoopConfig{Stream: s.fn}})

	if _, err := a.Prompt(context.Background(), "go"); !errors.Is(err, context.Canceled) {
		t.Fatalf("want an aborted run, got %v", err)
	}
	if !a.HasQueuedMessages() {
		t.Fatalf("the aborted run took the message:\n%s", roles(a.Messages()))
	}
	reply, err := a.Continue(context.Background())
	if err != nil || reply.Text() != "doing that" || a.HasQueuedMessages() {
		t.Fatalf("got %q, %v", reply.Text(), err)
	}
}
