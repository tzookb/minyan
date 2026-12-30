package minyan

import (
	"context"
	"errors"
	"testing"
)

func TestStreamYieldsTheRun(t *testing.T) {
	// Two parallel tools emit from their own goroutines.
	s := &scripted{replies: []Message{
		{Content: Parts{toolCall("1", "echo", `{"text":"a"}`), toolCall("2", "echo", `{"text":"b"}`)}, StopReason: StopToolUse},
		say("Both said."),
	}}
	a := New(Options{Model: fakeModel{}, Tools: []Tool{echoTool}, Loop: LoopConfig{Stream: s.fn}})
	var subscribed, streamed []Event
	a.Subscribe(func(e Event) { subscribed = append(subscribed, e) })

	seq := a.Stream(context.Background(), "go")
	if len(s.requests) != 0 || a.IsStreaming() {
		t.Fatal("the run started before the loop")
	}
	text := ""
	for e, err := range seq {
		if err != nil {
			t.Fatal(err)
		}
		streamed = append(streamed, e)
		text += e.TextDelta()
	}
	if text != "Both said." || len(streamed) == 0 || eventTypes(streamed) != eventTypes(subscribed) {
		t.Fatalf("text %q\nstreamed   %s\nsubscribed %s", text, eventTypes(streamed), eventTypes(subscribed))
	}
	if a.IsStreaming() || len(a.Messages()) != 5 {
		t.Fatalf("after the loop: streaming %v, %d messages", a.IsStreaming(), len(a.Messages()))
	}
}

func TestStreamBreakAbortsTheRun(t *testing.T) {
	calls := 0
	model := func(ctx context.Context, _ Model, _ StreamRequest, on func(StreamEvent)) Message {
		if calls++; calls > 1 {
			return Assistant("again")
		}
		m := Assistant("par")
		on(StreamEvent{Type: StreamStart, Partial: &m})
		on(StreamEvent{Type: StreamTextDelta, Delta: "par", Partial: &m})
		<-ctx.Done()
		m.StopReason = StopAborted
		return m
	}
	a := New(Options{Model: fakeModel{}, Loop: LoopConfig{Stream: model}})
	for e, err := range a.Stream(context.Background(), "go") {
		if err != nil {
			t.Fatal(err)
		}
		if e.TextDelta() != "" {
			break
		}
	}
	msgs := a.Messages()
	if a.IsStreaming() || len(msgs) != 2 || msgs[1].StopReason != StopAborted || msgs[1].Text() != "par" {
		t.Fatalf("streaming %v, messages %+v", a.IsStreaming(), msgs)
	}
	if reply, err := a.Prompt(context.Background(), "more"); err != nil || reply.Text() != "again" {
		t.Fatalf("next prompt: %+v, %v", reply, err)
	}
}

func TestStreamErrors(t *testing.T) {
	s := &scripted{replies: []Message{{StopReason: StopError, ErrorMessage: "overloaded"}}}
	a := New(Options{Model: fakeModel{}, Loop: LoopConfig{Stream: s.fn}})
	var last error
	errs := 0
	for e, err := range a.Stream(context.Background(), "go") {
		if e.Type == EventAgentStart {
			// A second run is refused, and sees none of the first one's events.
			n := 0
			for _, busy := range a.Stream(context.Background(), "me too") {
				if n++; !errors.Is(busy, ErrBusy) {
					t.Fatalf("want ErrBusy, got %v", busy)
				}
			}
			if n != 1 {
				t.Fatalf("busy stream yielded %d times", n)
			}
		}
		if last = err; err != nil {
			errs++
		}
	}
	var failed *RunError
	if errs != 1 || !errors.As(last, &failed) || failed.Message != "overloaded" {
		t.Fatalf("%d errors, last %v", errs, last)
	}
}

func TestStreamPanicReachesTheCaller(t *testing.T) {
	s := &scripted{onCall: func(int) { panic("boom") }}
	a := New(Options{Model: fakeModel{}, Loop: LoopConfig{Stream: s.fn}})
	defer func() {
		if r := recover(); r != "boom" || a.IsStreaming() {
			t.Fatalf("recovered %v, streaming %v", r, a.IsStreaming())
		}
	}()
	for range a.Stream(context.Background(), "go") {
	}
}
