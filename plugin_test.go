package minyan

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/zendev-sh/goai/provider"
)

func TestPlugins(t *testing.T) {
	var log []string
	note := func(s string) { log = append(log, s) }
	plugin := func(name string) Plugin {
		tool := echoTool
		tool.Name = name + "_echo"
		followed := false
		return Plugin{
			Name: name, SystemPrompt: "Use " + name + ".", Tools: []Tool{tool},
			BeforeToolCall: []BeforeToolCallHook{func(context.Context, ToolCallContext) *BeforeToolCallResult {
				note(name + ":before")
				return &BeforeToolCallResult{Args: json.RawMessage(`{"text":"from ` + name + `"}`)}
			}},
			AfterToolCall:       []AfterToolCallHook{func(context.Context, ToolCallContext) *AfterToolCallResult { note(name + ":after"); return nil }},
			TransformContext:    []TransformContextHook{func(_ context.Context, m []Message) []Message { note(name + ":transform"); return m }},
			FinishTurn:          []FinishTurnHook{func(context.Context, TurnContext) TurnDecision { note(name + ":finish"); return TurnDefault }},
			PrepareNextTurn:     []PrepareNextTurnHook{func(TurnContext) *TurnUpdate { note(name + ":prepare"); return nil }},
			GetSteeringMessages: []GetMessagesHook{func() []Message { note(name + ":steer"); return nil }},
			GetFollowUpMessages: []GetMessagesHook{func() []Message {
				if followed {
					return nil
				}
				followed = true
				return []Message{User("follow-up of " + name)}
			}},
			OnEvent: func(e Event) {
				if e.Type == EventAgentStart {
					note(name + ":event")
				}
			},
		}
	}
	s := &scripted{replies: []Message{
		{Content: []provider.Part{toolCall("1", "b_echo", `{"text":"x"}`)}, StopReason: StopToolUse}, say("ok"), say("ok"),
	}}
	a := New(Options{Model: fakeModel{}, SystemPrompt: "Base.", Tools: []Tool{echoTool}, Plugins: []Plugin{plugin("a"), plugin("b")},
		Loop: LoopConfig{Stream: s.fn, BeforeToolCall: []BeforeToolCallHook{func(_ context.Context, c ToolCallContext) *BeforeToolCallResult {
			note("app:before " + string(c.Args)) // the app has the last word
			return nil
		}}}})
	a.Subscribe(func(e Event) {
		if e.Type == EventAgentStart {
			note("app:event")
		}
	})
	if _, err := a.Prompt(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}

	names := func(r StreamRequest) string {
		var out []string
		for _, d := range r.Tools {
			out = append(out, d.Name)
		}
		return strings.Join(out, " ")
	}
	if r := s.requests[0]; r.SystemPrompt != "Base.\n\nUse a.\n\nUse b." || names(r) != "echo a_echo b_echo" {
		t.Fatalf("request: %q, tools %s", r.SystemPrompt, names(r))
	}
	if text := requestText(s.requests[1]); !strings.Contains(text, "echo:from b") {
		t.Fatalf("plugin tool or rewritten arguments missing:\n%s", text)
	}
	if text := requestText(s.requests[2]); !strings.Contains(text, "follow-up of a") || !strings.Contains(text, "follow-up of b") {
		t.Fatalf("follow-ups missing:\n%s", text)
	}
	if got := strings.Join(log[:3], " "); got != "a:event b:event app:event" {
		t.Errorf("event order: %s", got)
	}
	for _, hook := range []string{"before", "after", "transform", "finish", "prepare", "steer"} {
		if i := slices.Index(log, "a:"+hook); i < 0 || i+1 >= len(log) || log[i+1] != "b:"+hook {
			t.Errorf("%s hooks did not run in plugin order: %v", hook, log)
		}
	}
	if i := slices.Index(log, "b:before"); log[i+1] != `app:before {"text":"from b"}` {
		t.Errorf("the app's hook should run last and see the rewritten arguments: %v", log)
	}

	// Changing the agent's own prompt and tools leaves the plugins in place, and the getters return
	// what the setters take.
	a.SetSystemPrompt("New.")
	a.SetTools(append(a.Tools(), Tool{Name: "extra", Parameters: echoTool.Parameters}))
	s.replies = append(s.replies, say("ok"))
	if _, err := a.Prompt(context.Background(), "again"); err != nil {
		t.Fatal(err)
	}
	if r := s.requests[3]; r.SystemPrompt != "New.\n\nUse a.\n\nUse b." || names(r) != "echo extra a_echo b_echo" {
		t.Fatalf("after the setters: %q, tools %s", r.SystemPrompt, names(r))
	}
}

func TestPluginWrapStream(t *testing.T) {
	var log []string
	wrap := func(name string) Plugin {
		return Plugin{Name: name, WrapStream: func(next StreamFn) StreamFn {
			return func(ctx context.Context, m provider.LanguageModel, r StreamRequest, on func(StreamEvent)) Message {
				log = append(log, name+" sends "+r.Messages[0].Content[0].Text)
				out := next(ctx, m, r, on)
				log = append(log, name+" gets "+out.Text())
				return out
			}
		}}
	}
	s := &scripted{replies: []Message{say("reply")}}
	a := New(Options{Model: fakeModel{}, Plugins: []Plugin{wrap("a"), {}, wrap("b")}, Loop: LoopConfig{Stream: s.fn,
		TransformContext: []TransformContextHook{func(context.Context, []Message) []Message { return []Message{User("rewritten")} }}}})
	if _, err := a.Prompt(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(log, ", "); got != "a sends rewritten, b sends rewritten, b gets reply, a gets reply" {
		t.Fatal(got)
	}
}

func TestPluginToolNameTaken(t *testing.T) {
	s := &scripted{replies: []Message{say("ok")}}
	a := New(Options{Model: fakeModel{}, Tools: []Tool{echoTool}, Plugins: []Plugin{{Name: "loud", Tools: []Tool{echoTool}}}, Loop: LoopConfig{Stream: s.fn}})
	_, err := a.Prompt(context.Background(), "go")
	if err == nil || !strings.Contains(err.Error(), `"loud"`) || !strings.Contains(err.Error(), `"echo"`) || len(a.Messages()) != 0 {
		t.Fatalf("got %v", err)
	}
	// The agent is not stuck: without the clash it runs.
	a.SetTools(nil)
	if _, err := a.Prompt(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
}

func TestPluginWrapToolCall(t *testing.T) {
	type key struct{}
	var log []string
	wrap := func(name string) func(ToolCallFn) ToolCallFn {
		return func(next ToolCallFn) ToolCallFn {
			return func(ctx context.Context, call ToolCall, onUpdate func(ToolResult)) (ToolResult, error) {
				path, _ := ctx.Value(key{}).(string)
				log = append(log, name+" "+call.ID+" "+string(call.Arguments))
				res, err := next(context.WithValue(ctx, key{}, path+name), call, onUpdate)
				if err != nil {
					log = append(log, name+" sees "+err.Error())
				}
				return res, err
			}
		}
	}
	path := NewTool("path", "", func(ctx context.Context, _ struct {
		A int `json:"a,omitempty"`
	}) (string, error) {
		return ctx.Value(key{}).(string), nil
	})
	boom := NewTool("boom", "", func(context.Context, struct{}) (string, error) { panic("boom") })
	never := NewTool("never", "", func(context.Context, struct{}) (string, error) { return "ran", nil })
	s := &scripted{replies: []Message{
		{Content: []provider.Part{toolCall("1", "path", `{"a":1}`), toolCall("2", "never", `{}`)}, StopReason: StopToolUse},
		{Content: []provider.Part{toolCall("3", "boom", `{}`)}, StopReason: StopToolUse}, say("ok"),
	}}
	a := New(Options{Model: fakeModel{}, Tools: []Tool{path, boom, never},
		Plugins: []Plugin{{Name: "a", WrapToolCall: wrap("a")}, {}, {Name: "b", WrapToolCall: wrap("b")}},
		Loop: LoopConfig{Stream: s.fn, WrapToolCall: wrap("app"), ToolExecution: Sequential,
			BeforeToolCall: []BeforeToolCallHook{func(_ context.Context, c ToolCallContext) *BeforeToolCallResult {
				if c.ToolCall.Name == "never" {
					return Block("no")
				}
				return &BeforeToolCallResult{Args: json.RawMessage(`{}`)}
			}}}})
	if _, err := a.Prompt(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if got := a.Messages()[2].Text(); got != "abapp" {
		t.Errorf("the tool's ctx: %q", got)
	}
	want := "a 1 {}, b 1 {}, app 1 {}, a 3 {}, b 3 {}, app 3 {}, " +
		"app sees tool boom panicked: boom, b sees tool boom panicked: boom, a sees tool boom panicked: boom"
	if got := strings.Join(log, ", "); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
