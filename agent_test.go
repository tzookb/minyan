package minyan

import (
	"context"
	"testing"
)

func TestPromptReturnsTheReply(t *testing.T) {
	s := &scripted{replies: []Message{
		{Content: Parts{Text("Let me check."), toolCall("1", "echo", `{"text":"hi"}`)}, StopReason: StopToolUse},
		say("It said hi."),
		say("A png."),
	}}
	a := New(Options{Model: fakeModel{}, Tools: []Tool{echoTool}, Loop: LoopConfig{Stream: s.fn}})
	streamed := ""
	a.Subscribe(func(e Event) { streamed += e.TextDelta() })

	reply, err := a.Prompt(context.Background(), "go")
	if err != nil || reply.Text() != "It said hi." || reply.ID == "" {
		t.Fatalf("got %+v, %v", reply, err)
	}
	if streamed != "Let me check.It said hi." {
		t.Fatalf("streamed %q", streamed)
	}

	reply, err = a.Prompt(context.Background(), "What is this?", Image("image/png", []byte("png")))
	if err != nil || reply.Text() != "A png." {
		t.Fatalf("got %+v, %v", reply, err)
	}
	msgs := s.requests[2].Messages
	if c := msgs[len(msgs)-1].Content; len(c) != 2 || c[0].Text != "What is this?" || c[1].MediaType != "image/png" {
		t.Fatalf("sent %+v", c)
	}
}

func TestEventDeltas(t *testing.T) {
	text := Event{AssistantEvent: &StreamEvent{Type: "text_delta", Delta: "x"}}
	thinking := Event{AssistantEvent: &StreamEvent{Type: "thinking_delta", Delta: "y"}}
	args := Event{AssistantEvent: &StreamEvent{Type: "toolcall_delta", Delta: "z"}}
	if text.TextDelta() != "x" || text.ThinkingDelta() != "" || thinking.TextDelta() != "" || thinking.ThinkingDelta() != "y" ||
		args.TextDelta() != "" || (Event{}).TextDelta() != "" {
		t.Fatal("wrong deltas")
	}
}
