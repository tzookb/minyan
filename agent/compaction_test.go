package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/zendev-sh/goai/provider"
)

func say(text string) Message {
	return Message{Content: []provider.Part{textPart(text)}, StopReason: StopStop}
}

// long is about n tokens of text that starts with name.
func long(name string, n int) string { return name + " " + strings.Repeat("abcd", n) }

func requestText(r StreamRequest) string {
	var b strings.Builder
	for _, m := range r.Messages {
		b.WriteString(string(m.Role) + ":")
		for _, p := range m.Content {
			b.WriteString(p.Text + p.ToolName + p.ToolOutput)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func checkChain(t *testing.T, msgs []Message) {
	t.Helper()
	seen := map[string]bool{}
	parent := ""
	for i, m := range msgs {
		if m.ID == "" || seen[m.ID] || m.ParentID != parent {
			t.Fatalf("message %d (%s): id %q parent %q, want parent %q", i, m.Role, m.ID, m.ParentID, parent)
		}
		seen[m.ID] = true
		parent = m.ID
	}
}

func reload(t *testing.T, msgs []Message) []Message {
	t.Helper()
	b, err := json.Marshal(msgs)
	if err != nil {
		t.Fatal(err)
	}
	var out []Message
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMessageIDs(t *testing.T) {
	for _, mode := range []ExecutionMode{Parallel, Sequential} {
		s := &scripted{replies: []Message{
			{Content: []provider.Part{toolCall("a", "echo", `{"text":"1"}`), toolCall("b", "echo", `{"text":"2"}`)}, StopReason: StopToolUse},
			{Content: []provider.Part{toolCall("c", "echo", `{"text":"3"}`)}, StopReason: StopLength},
			say("done"), say("again"),
		}}
		a := New(Options{Model: fakeModel{}, Tools: []Tool{echoTool}, Loop: LoopConfig{Stream: s.fn, ToolExecution: mode}})
		var ended []Message
		a.Subscribe(func(e Event) {
			if e.Type == EventMessageEnd {
				ended = append(ended, *e.Message)
			}
		})
		if err := a.Prompt(context.Background(), UserText("go")); err != nil {
			t.Fatal(err)
		}
		if err := a.AppendMessages(Message{Role: RoleCustom, CustomType: "note"}); err != nil {
			t.Fatal(err)
		}
		if err := a.Prompt(context.Background(), UserText("more")); err != nil {
			t.Fatal(err)
		}
		msgs := a.Messages()
		if len(msgs) != 10 {
			t.Fatalf("%d messages", len(msgs))
		}
		checkChain(t, msgs)
		for _, m := range ended {
			if !slices.ContainsFunc(msgs, func(x Message) bool { return x.ID == m.ID }) {
				t.Fatalf("event carried another id: %+v", m)
			}
		}
	}

	// A transcript without IDs gets the same ones every time.
	saved := []Message{UserText("a"), say("b"), UserText("c")}
	one, two := New(Options{Messages: saved}).Messages(), New(Options{Messages: saved}).Messages()
	checkChain(t, one)
	if one[2].ID != two[2].ID || saved[0].ID != "" {
		t.Fatalf("ids: %+v %+v", one, saved)
	}
}

// history is four exchanges of about 200 tokens.
func history() []Message {
	var out []Message
	for _, n := range []string{"one", "two", "three", "four"} {
		r := say(long("answer-"+n, 100))
		r.Role = RoleAssistant
		out = append(out, UserText(long("ask-"+n, 100)), r)
	}
	return out
}

func TestCompactAtThreshold(t *testing.T) {
	s := &scripted{replies: []Message{say("SUMMARY-1"), say("reply")}}
	opts := Options{Model: fakeModel{}, Messages: history(), Loop: LoopConfig{Stream: s.fn,
		Compaction:    Compaction{ContextWindow: 1000, ReserveTokens: 300, KeepRecentTokens: 200},
		StreamOptions: StreamOptions{PromptCaching: true, MaxOutputTokens: 5}}}
	a := New(opts)
	evs, sink := collect()
	a.Subscribe(sink)
	if err := a.Prompt(context.Background(), UserText("next")); err != nil {
		t.Fatal(err)
	}
	if got, want := eventTypes(*evs), "agent_start,turn_start,message_start,message_end,"+
		"compaction_start,message_start,message_end,compaction_end,"+
		"message_start,message_update,message_end,turn_end,agent_end"; got != want {
		t.Fatalf("events:\n got %s\nwant %s", got, want)
	}

	ask := s.requests[0]
	if text := requestText(ask); !strings.Contains(text, "ask-one") || !strings.Contains(text, "[Assistant]: answer-three") ||
		strings.Contains(text, "ask-four") || ask.Options.PromptCaching || ask.Options.MaxOutputTokens != 0 || len(ask.Tools) != 0 {
		t.Fatalf("summary request: %+v\n%s", ask.Options, text)
	}
	got := requestText(s.requests[1])
	if !strings.HasPrefix(got, "user:") || !strings.Contains(got, "SUMMARY-1") || !strings.Contains(got, "ask-four") ||
		!strings.Contains(got, "user:next") || strings.Contains(got, "answer-three") {
		t.Fatalf("request after compaction:\n%s", got)
	}

	// Nothing is lost from the transcript, and a reloaded one sends the model the same.
	msgs := a.Messages()
	if len(msgs) != 11 || !isCompaction(msgs[9]) {
		t.Fatalf("%d messages", len(msgs))
	}
	checkChain(t, msgs)
	saved := reload(t, msgs)
	cfg := opts.Loop.withDefaults()
	if x, y := requestText(StreamRequest{Messages: cfg.ConvertToLLM(modelView(msgs, nil, cfg))}),
		requestText(StreamRequest{Messages: cfg.ConvertToLLM(modelView(saved, nil, cfg))}); x != y {
		t.Fatalf("reloaded view differs:\n%s\n%s", x, y)
	}

	// The next one folds the previous summary in, and starts at the messages that one kept.
	s = &scripted{replies: []Message{say("SUMMARY-2"), say("reply")}}
	opts.Messages, opts.Loop.Stream = saved, s.fn
	a = New(opts)
	if err := a.Prompt(context.Background(), UserText(long("big", 500))); err != nil {
		t.Fatal(err)
	}
	if text := requestText(s.requests[0]); !strings.Contains(text, "<previous-summary>\nSUMMARY-1") ||
		!strings.Contains(text, "ask-four") || strings.Contains(text, "ask-one") {
		t.Fatalf("second summary request:\n%s", text)
	}
	if text := requestText(s.requests[1]); !strings.Contains(text, "SUMMARY-2") || strings.Contains(text, "SUMMARY-1") ||
		strings.Contains(text, "ask-four") || !strings.Contains(text, "big") {
		t.Fatalf("after the second compaction:\n%s", text)
	}
}

func TestContextTokens(t *testing.T) {
	c := &Context{Messages: identify(history())}
	c.Messages[7].Usage = provider.Usage{InputTokens: 10, CacheReadTokens: 5000, CacheWriteTokens: 200, OutputTokens: 30}
	c.Messages = append(c.Messages, UserText(strings.Repeat("abcd", 7)))
	if n := contextTokens(c, LoopConfig{}); n != 5247 {
		t.Fatalf("with usage: %d", n)
	}
	// Usage from before a compaction says nothing about the context after it.
	c.Messages = append(c.Messages, Message{Role: RoleCustom, CustomType: CompactionType,
		Data: CompactionData{Summary: "s", FirstKeptID: c.Messages[6].ID}})
	if n := contextTokens(c, LoopConfig{}); n < 200 || n > 300 {
		t.Fatalf("after compaction: %d", n)
	}
}

func TestCutPoint(t *testing.T) {
	call := Message{Role: RoleAssistant, Content: []provider.Part{toolCall("a", "echo", `{}`)}, StopReason: StopToolUse}
	result := Message{Role: RoleToolResult, ToolCallID: "a", Content: []provider.Part{textPart(long("r", 100))}}
	failed := Message{Role: RoleAssistant, StopReason: StopError}
	note := Message{Role: RoleCustom}
	u := UserText(long("u", 100))
	for _, tt := range []struct {
		name string
		msgs []Message
		keep int
		want int
	}{
		{"fits", []Message{u, u}, 1000, 0},
		{"at a user message", []Message{u, call, result, u}, 100, 3},
		{"result keeps its call", []Message{u, call, result}, 50, 1},
		{"all results of the call", []Message{u, call, result, result}, 50, 1},
		{"failed reply is no start", []Message{u, call, result, failed}, 50, 1},
		{"only custom messages before", []Message{note, u}, 50, 0},
		{"one huge message", []Message{u}, 50, 0},
	} {
		if got := cutPoint(tt.msgs, tt.keep); got != tt.want {
			t.Errorf("%s: %d, want %d", tt.name, got, tt.want)
		}
	}
}

func TestCompactOnOverflow(t *testing.T) {
	tooLong := Message{StopReason: StopError, ErrorMessage: "prompt is too long: 213462 tokens > 200000 maximum"}
	run := func(replies ...Message) (*Agent, *scripted) {
		s := &scripted{replies: replies}
		a := New(Options{Model: fakeModel{}, Messages: history(), Loop: LoopConfig{Stream: s.fn,
			Compaction: Compaction{ContextWindow: 100_000, KeepRecentTokens: 250}}})
		if err := a.Prompt(context.Background(), UserText("next")); err != nil {
			t.Fatal(err)
		}
		checkChain(t, a.Messages())
		return a, s
	}

	a, s := run(tooLong, say("SUMMARY"), say("reply"))
	if text := requestText(s.requests[2]); a.LastError() != "" || !strings.Contains(text, "SUMMARY") || !strings.Contains(text, "user:next") {
		t.Fatalf("retry (%q):\n%s", a.LastError(), text)
	}
	// Only one retry.
	if a, s = run(tooLong, say("SUMMARY"), tooLong); len(s.requests) != 3 || a.LastError() == "" {
		t.Fatalf("%d requests, error %q", len(s.requests), a.LastError())
	}
	// No summary, no retry: the first error stands.
	if a, s = run(tooLong, Message{StopReason: StopLength}); len(s.requests) != 2 || a.LastError() != tooLong.ErrorMessage {
		t.Fatalf("%d requests, error %q", len(s.requests), a.LastError())
	}
}

func TestCompactManually(t *testing.T) {
	s := &scripted{replies: []Message{{StopReason: StopLength, Content: []provider.Part{textPart("half")}}, say("SUMMARY")}}
	a := New(Options{Model: fakeModel{}, Messages: history(), Loop: LoopConfig{Stream: s.fn, Compaction: Compaction{KeepRecentTokens: 250}}})
	var infos []CompactionInfo
	a.Subscribe(func(e Event) {
		if e.Type == EventCompactionEnd {
			infos = append(infos, *e.Compaction)
		}
	})
	if err := a.Compact(context.Background(), ""); err == nil || len(a.Messages()) != 8 {
		t.Fatalf("a cut-off summary was used: %v", err)
	}
	if err := a.Compact(context.Background(), "keep the prices"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(requestText(s.requests[1]), "keep the prices") {
		t.Fatal("instructions not sent")
	}
	if len(infos) != 2 || infos[0].Error == "" || infos[1].Error != "" || infos[1].Reason != CompactManual {
		t.Fatalf("events: %+v", infos)
	}
	if err := a.Compact(context.Background(), ""); !errors.Is(err, ErrNothingToCompact) {
		t.Fatalf("second: %v", err)
	}
	// The last real message is still a reply, so there is nothing to continue from.
	if err := a.Continue(context.Background()); err == nil {
		t.Fatal("continued after a reply")
	}
}

func TestCompactKeepsFoundTools(t *testing.T) {
	hidden := echoTool
	hidden.Name, hidden.Description, hidden.Deferred = "hidden", "HIDDEN-DEFINITION", true
	for _, mode := range []DeferredLoading{LoadInResult, LoadInToolList} {
		s := &scripted{replies: []Message{
			{Content: []provider.Part{toolCall("s", ToolSearchName, `{"query":"hidden"}`)}, StopReason: StopToolUse},
			say(long("found", 300)), say("SUMMARY-1"), say(long("more", 300)), say("SUMMARY-2"), say("ok"),
		}}
		a := New(Options{Model: fakeModel{}, Tools: []Tool{hidden}, Loop: LoopConfig{Stream: s.fn, DeferredLoading: mode,
			Compaction: Compaction{KeepRecentTokens: 100}}})
		ctx := context.Background()
		// The second compaction no longer sees the search, only what the first carried over.
		for i := range 2 {
			if err := a.Prompt(ctx, UserText("go")); err != nil {
				t.Fatal(err)
			}
			if err := a.Compact(ctx, ""); err != nil {
				t.Fatalf("%s, compaction %d: %v", mode, i+1, err)
			}
		}
		if err := a.Prompt(ctx, UserText("use it")); err != nil {
			t.Fatal(err)
		}
		last := s.requests[len(s.requests)-1]
		_, listed := findTool(last.Tools, "hidden")
		inText := strings.Contains(requestText(last), "HIDDEN-DEFINITION")
		if listed != (mode == LoadInToolList) || inText != (mode == LoadInResult) || !strings.Contains(requestText(last), "SUMMARY-2") {
			t.Fatalf("%s: listed=%v inText=%v\n%s", mode, listed, inText, requestText(last))
		}
	}
}

func TestStartFromExistingConversation(t *testing.T) {
	s := &scripted{replies: []Message{say("ok")}}
	a := New(Options{Model: fakeModel{}, Loop: LoopConfig{Stream: s.fn},
		Messages: []Message{UserText("plan a trip"), AssistantText("how many days?")}})
	if err := a.Prompt(context.Background(), UserText("4")); err != nil {
		t.Fatal(err)
	}
	if got := requestText(s.requests[0]); got != "user:plan a trip\nassistant:how many days?\nuser:4\n" {
		t.Fatalf("request:\n%s", got)
	}
	checkChain(t, a.Messages())
}
