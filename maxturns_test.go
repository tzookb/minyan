package minyan

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func callsEcho(stop StopReason) Message {
	return Message{Content: Parts{toolCall("c", "echo", `{"text":"hi"}`)}, StopReason: stop}
}

func TestMaxTurns(t *testing.T) {
	done := Message{Content: Parts{textPart("done")}, StopReason: StopStop}
	more, cut := callsEcho(StopToolUse), callsEcho(StopLength)
	goOn := func(context.Context, TurnContext) TurnDecision { return TurnContinue }
	end := func(context.Context, TurnContext) TurnDecision { return TurnEnd }
	for _, tt := range []struct {
		name    string
		max     int
		replies []Message
		finish  FinishTurnHook
		calls   int
		want    error
	}{
		{name: "no limit", replies: []Message{more, more, more, done}, calls: 4},
		{name: "tool calls", max: 2, replies: []Message{more, more, done}, calls: 2, want: ErrMaxTurns},
		{name: "truncated replies", max: 2, replies: []Message{cut, cut, done}, calls: 2, want: ErrMaxTurns},
		{name: "finished on the last turn", max: 2, replies: []Message{more, done}, calls: 2},
		{name: "a hook continues", max: 2, replies: []Message{done, done, done}, finish: goOn, calls: 2, want: ErrMaxTurns},
		{name: "a hook ends", max: 1, replies: []Message{more, done}, finish: end, calls: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &scripted{replies: tt.replies}
			a := New(Options{Model: fakeModel{}, Tools: []Tool{echoTool},
				Loop: LoopConfig{Stream: s.fn, MaxTurns: tt.max, FinishTurn: []FinishTurnHook{tt.finish}}})
			evs, sink := collect()
			a.Subscribe(sink)
			_, err := a.Prompt(context.Background(), "go")
			if err != tt.want || len(s.requests) != tt.calls {
				t.Fatalf("%d calls, error %v", len(s.requests), err)
			}
			if last := (*evs)[len(*evs)-1]; last.Type != EventAgentEnd {
				t.Fatalf("last event %s", last.Type)
			}
		})
	}
}

// The transcript is complete after ErrMaxTurns, and Continue counts from zero.
func TestMaxTurnsContinue(t *testing.T) {
	more := callsEcho(StopToolUse)
	s := &scripted{replies: []Message{more, more, {Content: Parts{textPart("done")}, StopReason: StopStop}}}
	a := New(Options{Model: fakeModel{}, Tools: []Tool{echoTool}, Loop: LoopConfig{Stream: s.fn, MaxTurns: 1}})
	var err error
	for _, e := range a.Stream(context.Background(), "go") {
		err = e
	}
	if !errors.Is(err, ErrMaxTurns) {
		t.Fatalf("Stream: %v", err)
	}
	if msgs := a.Messages(); msgs[len(msgs)-1].Text() != "echo:hi" {
		t.Fatalf("the last tool call was not answered: %+v", msgs)
	}
	if _, err := a.Continue(context.Background()); !errors.Is(err, ErrMaxTurns) {
		t.Fatalf("first Continue: %v", err)
	}
	if reply, err := a.Continue(context.Background()); err != nil || reply.Text() != "done" {
		t.Fatalf("second Continue: %q, %v", reply.Text(), err)
	}
}

func TestMaxTurnsKeepsQueue(t *testing.T) {
	done := Message{Content: Parts{textPart("done")}, StopReason: StopStop}
	s := &scripted{replies: []Message{done, done, done}}
	a := New(Options{Model: fakeModel{}, Loop: LoopConfig{Stream: s.fn, MaxTurns: 1}})
	s.onCall = func(n int) {
		if n == 0 {
			a.Steer("one")
			a.FollowUp("two")
		}
	}
	if _, err := a.Prompt(context.Background(), "go"); err != nil || len(s.requests) != 1 || !a.HasQueuedMessages() {
		t.Fatalf("%d calls, queued %v, error %v", len(s.requests), a.HasQueuedMessages(), err)
	}
	for a.HasQueuedMessages() {
		if _, err := a.Continue(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.requests) != 3 {
		t.Fatalf("%d calls", len(s.requests))
	}
}

// Aborting during the last allowed turn is still an abort.
func TestMaxTurnsAborted(t *testing.T) {
	s := &scripted{replies: []Message{callsEcho(StopToolUse)}}
	a := New(Options{Model: fakeModel{}, Loop: LoopConfig{Stream: s.fn, MaxTurns: 1}})
	stop := echoTool
	stop.Execute = func(context.Context, string, json.RawMessage, func(ToolResult)) (ToolResult, error) {
		a.Abort()
		return TextResult("", nil), nil
	}
	a.SetTools([]Tool{stop})
	if _, err := a.Prompt(context.Background(), "go"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestMaxTurnsIgnoresOverflow(t *testing.T) {
	s := &scripted{replies: []Message{
		{StopReason: StopError, ErrorMessage: "prompt is too long: 250000 tokens > 200000 maximum"},
		{Content: Parts{textPart("SUMMARY")}, StopReason: StopStop},
		{Content: Parts{textPart("done")}, StopReason: StopStop},
	}}
	a := New(Options{Model: fakeModel{}, Messages: []Message{User("old"), Assistant("older reply")},
		Loop: LoopConfig{Stream: s.fn, MaxTurns: 1, Compaction: Compaction{ContextWindow: 200_000, KeepRecentTokens: 1}}})
	if reply, err := a.Prompt(context.Background(), "go"); err != nil || reply.Text() != "done" {
		t.Fatalf("%d calls, %q, %v", len(s.requests), reply.Text(), err)
	}
}

func TestMaxTurnsRunLoopContinue(t *testing.T) {
	s := &scripted{replies: []Message{callsEcho(StopToolUse)}}
	c := &Context{Messages: []Message{User("go")}, Tools: []Tool{echoTool}}
	msgs, err := RunLoopContinue(context.Background(), c, LoopConfig{Stream: s.fn, MaxTurns: 1}, nil)
	if !errors.Is(err, ErrMaxTurns) || len(msgs) != 2 {
		t.Fatalf("%d messages, %v", len(msgs), err)
	}
}
