package minyan

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zendev-sh/goai/provider"
)

// runEcho runs one echo tool call with text "a" through the loop and returns the tool result message.
func runEcho(t *testing.T, cfg LoopConfig) Message {
	t.Helper()
	return runEchoWith(t, cfg, nil)
}

func runEchoWith(t *testing.T, cfg LoopConfig, emit EventSink) Message {
	t.Helper()
	s := &scripted{replies: []Message{
		{Content: []provider.Part{toolCall("1", "echo", `{"text":"a"}`)}, StopReason: StopToolUse},
		{Content: []provider.Part{textPart("done")}, StopReason: StopStop},
	}}
	cfg.Stream = s.fn
	out := RunLoop(context.Background(), []Message{User("go")}, &Context{Tools: []Tool{echoTool}}, cfg, emit)
	if len(out) < 3 || out[2].Role != RoleToolResult {
		t.Fatalf("no tool result in %+v", out)
	}
	return out[2]
}

func argsText(raw json.RawMessage) string {
	var a struct{ Text string }
	_ = json.Unmarshal(raw, &a)
	return a.Text
}

func TestBeforeToolCallHooks(t *testing.T) {
	block := func(reason string) BeforeToolCallHook {
		return func(context.Context, ToolCallContext) *BeforeToolCallResult {
			return &BeforeToolCallResult{Block: true, Reason: reason}
		}
	}
	rewrite := func(text string) BeforeToolCallHook {
		return func(context.Context, ToolCallContext) *BeforeToolCallResult {
			return &BeforeToolCallResult{Args: json.RawMessage(`{"text":"` + text + `"}`)}
		}
	}
	pass := func(context.Context, ToolCallContext) *BeforeToolCallResult { return nil }

	tests := []struct {
		name      string
		hooks     []BeforeToolCallHook
		wantText  string
		wantErr   bool
		wantSeen  string // args text each hook saw, in order
		wantCalls int
	}{
		{name: "no hooks", hooks: nil, wantText: "echo:a"},
		{name: "nil hook is skipped", hooks: []BeforeToolCallHook{nil, pass}, wantText: "echo:a", wantSeen: "a", wantCalls: 1},
		{name: "all pass", hooks: []BeforeToolCallHook{pass, pass}, wantText: "echo:a", wantSeen: "a,a", wantCalls: 2},
		{name: "first block wins and stops the chain", hooks: []BeforeToolCallHook{block("first"), block("second")}, wantText: "first", wantErr: true, wantSeen: "a", wantCalls: 1},
		{name: "block after pass", hooks: []BeforeToolCallHook{pass, block("second")}, wantText: "second", wantErr: true, wantSeen: "a,a", wantCalls: 2},
		{name: "rewrite is seen by later hooks", hooks: []BeforeToolCallHook{rewrite("b"), pass}, wantText: "echo:b", wantSeen: "a,b", wantCalls: 2},
		{name: "last rewrite wins", hooks: []BeforeToolCallHook{rewrite("b"), rewrite("c")}, wantText: "echo:c", wantSeen: "a,b", wantCalls: 2},
		{name: "block after rewrite", hooks: []BeforeToolCallHook{rewrite("b"), block("no")}, wantText: "no", wantErr: true, wantSeen: "a,b", wantCalls: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen []string
			hooks := make([]BeforeToolCallHook, len(tt.hooks))
			for i, h := range tt.hooks {
				if h == nil {
					continue
				}
				hooks[i] = func(ctx context.Context, c ToolCallContext) *BeforeToolCallResult {
					seen = append(seen, argsText(c.Args))
					return h(ctx, c)
				}
			}
			res := runEcho(t, LoopConfig{BeforeToolCall: hooks})
			if got := res.Text(); got != tt.wantText {
				t.Errorf("result = %q, want %q", got, tt.wantText)
			}
			if res.IsError != tt.wantErr {
				t.Errorf("IsError = %v, want %v", res.IsError, tt.wantErr)
			}
			if len(seen) != tt.wantCalls {
				t.Errorf("hook calls = %d, want %d", len(seen), tt.wantCalls)
			}
			if got := strings.Join(seen, ","); got != tt.wantSeen {
				t.Errorf("hooks saw %q, want %q", got, tt.wantSeen)
			}
		})
	}
}

func TestAfterToolCallHooks(t *testing.T) {
	content := func(text string) AfterToolCallHook {
		return func(context.Context, ToolCallContext) *AfterToolCallResult {
			return &AfterToolCallResult{Content: Parts{textPart(text)}}
		}
	}
	isError := func(v bool) AfterToolCallHook {
		return func(context.Context, ToolCallContext) *AfterToolCallResult {
			return &AfterToolCallResult{IsError: &v}
		}
	}
	pass := func(context.Context, ToolCallContext) *AfterToolCallResult { return nil }

	tests := []struct {
		name     string
		hooks    []AfterToolCallHook
		wantText string
		wantErr  bool
		wantSeen string // result text each hook saw, in order
	}{
		{name: "no hooks", hooks: nil, wantText: "echo:a"},
		{name: "nil hook is skipped", hooks: []AfterToolCallHook{nil, pass}, wantText: "echo:a", wantSeen: "echo:a"},
		{name: "override is seen by later hooks", hooks: []AfterToolCallHook{content("x"), pass}, wantText: "x", wantSeen: "echo:a,x"},
		{name: "last override wins", hooks: []AfterToolCallHook{content("x"), content("y")}, wantText: "y", wantSeen: "echo:a,x"},
		{name: "fields from different hooks combine", hooks: []AfterToolCallHook{content("x"), isError(true)}, wantText: "x", wantErr: true, wantSeen: "echo:a,x"},
		{name: "later hook can clear an error", hooks: []AfterToolCallHook{isError(true), isError(false)}, wantText: "echo:a", wantSeen: "echo:a,echo:a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen []string
			hooks := make([]AfterToolCallHook, len(tt.hooks))
			for i, h := range tt.hooks {
				if h == nil {
					continue
				}
				hooks[i] = func(ctx context.Context, c ToolCallContext) *AfterToolCallResult {
					seen = append(seen, Message{Content: c.Result.Content}.Text())
					return h(ctx, c)
				}
			}
			res := runEcho(t, LoopConfig{AfterToolCall: hooks})
			if got := res.Text(); got != tt.wantText {
				t.Errorf("result = %q, want %q", got, tt.wantText)
			}
			if res.IsError != tt.wantErr {
				t.Errorf("IsError = %v, want %v", res.IsError, tt.wantErr)
			}
			if got := strings.Join(seen, ","); got != tt.wantSeen {
				t.Errorf("hooks saw %q, want %q", got, tt.wantSeen)
			}
		})
	}
}

func TestTransformContextHooks(t *testing.T) {
	s := &scripted{replies: []Message{{Content: []provider.Part{textPart("ok")}, StopReason: StopStop}}}
	var secondSaw int
	cfg := LoopConfig{Stream: s.fn, TransformContext: []TransformContextHook{
		func(_ context.Context, msgs []Message) []Message {
			return append(append([]Message(nil), msgs...), User("injected"))
		},
		nil,
		func(_ context.Context, msgs []Message) []Message { secondSaw = len(msgs); return msgs },
	}}
	RunLoop(context.Background(), []Message{User("go")}, &Context{}, cfg, nil)
	if secondSaw != 2 {
		t.Errorf("second hook saw %d messages, want 2", secondSaw)
	}
	if got := len(s.requests[0].Messages); got != 2 {
		t.Errorf("model got %d messages, want 2", got)
	}
}

func TestGetMessagesHooksAreJoined(t *testing.T) {
	once := func(text string) GetMessagesHook {
		done := false
		return func() []Message {
			if done {
				return nil
			}
			done = true
			return []Message{User(text)}
		}
	}
	s := &scripted{replies: []Message{
		{Content: []provider.Part{textPart("first")}, StopReason: StopStop},
		{Content: []provider.Part{textPart("second")}, StopReason: StopStop},
	}}
	cfg := LoopConfig{Stream: s.fn, GetFollowUpMessages: []GetMessagesHook{once("f1"), nil, once("f2")}}
	out := RunLoop(context.Background(), []Message{User("go")}, &Context{}, cfg, nil)
	var seq []string
	for _, m := range out {
		seq = append(seq, m.Text())
	}
	if got, want := strings.Join(seq, ","), "go,first,f1,f2,second"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestFinishTurnHooks(t *testing.T) {
	tests := []struct {
		name     string
		returns  []TurnDecision
		want     TurnDecision
		wantSeen string // TurnContext.Decision each hook saw
	}{
		{name: "no hooks", want: TurnDefault},
		{name: "all default", returns: []TurnDecision{TurnDefault, TurnDefault}, want: TurnDefault, wantSeen: ","},
		{name: "continue from any hook", returns: []TurnDecision{TurnDefault, TurnContinue}, want: TurnContinue, wantSeen: ","},
		{name: "default after continue keeps continue", returns: []TurnDecision{TurnContinue, TurnDefault}, want: TurnContinue, wantSeen: ",continue"},
		{name: "end beats earlier continue", returns: []TurnDecision{TurnContinue, TurnEnd}, want: TurnEnd, wantSeen: ",continue"},
		{name: "end beats later continue and later hooks still run", returns: []TurnDecision{TurnEnd, TurnContinue, TurnDefault}, want: TurnEnd, wantSeen: ",end,end"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen []string
			var hooks []FinishTurnHook
			for _, d := range tt.returns {
				hooks = append(hooks, func(_ context.Context, tc TurnContext) TurnDecision {
					seen = append(seen, string(tc.Decision))
					return d
				})
			}
			if got := finishTurn(context.Background(), hooks, TurnContext{}); got != tt.want {
				t.Errorf("decision = %q, want %q", got, tt.want)
			}
			if got := strings.Join(seen, ","); got != tt.wantSeen {
				t.Errorf("hooks saw %q, want %q", got, tt.wantSeen)
			}
		})
	}
}

func TestPrepareNextTurnHooks(t *testing.T) {
	c1, c2 := &Context{SystemPrompt: "c1"}, &Context{SystemPrompt: "c2"}
	var sawContext string
	hooks := []PrepareNextTurnHook{
		func(TurnContext) *TurnUpdate {
			return &TurnUpdate{Context: c1, Messages: []Message{User("m1")}, ThinkingLevel: "low"}
		},
		nil,
		func(TurnContext) *TurnUpdate { return nil },
		func(tc TurnContext) *TurnUpdate {
			sawContext = tc.Context.SystemPrompt
			return &TurnUpdate{Context: c2, Messages: []Message{User("m2")}}
		},
	}
	u := prepareNextTurn(hooks, TurnContext{Context: &Context{SystemPrompt: "start"}})
	if sawContext != "c1" {
		t.Errorf("later hook saw context %q, want c1", sawContext)
	}
	if u.Context != c2 {
		t.Errorf("context = %q, want c2 (last wins)", u.Context.SystemPrompt)
	}
	if u.ThinkingLevel != "low" {
		t.Errorf("thinking level = %q, want low (kept from earlier hook)", u.ThinkingLevel)
	}
	if len(u.Messages) != 2 || u.Messages[0].Text() != "m1" || u.Messages[1].Text() != "m2" {
		t.Errorf("messages = %+v, want m1,m2", u.Messages)
	}
	u = prepareNextTurn([]PrepareNextTurnHook{nil, func(TurnContext) *TurnUpdate { return nil }}, TurnContext{})
	if u.Context != nil || u.Messages != nil || u.Model != nil || u.ThinkingLevel != "" {
		t.Errorf("hooks that return nil changed something: %+v", u)
	}
}

// A panic on a tool's goroutine would end the process; it has to arrive where the app can recover.
func TestHookPanicReachesCaller(t *testing.T) {
	afterTool := func(context.Context, ToolCallContext) *AfterToolCallResult { panic("hook") }
	onToolEnd := func(e Event) {
		if e.Type == EventToolEnd {
			panic("subscriber")
		}
	}
	for _, mode := range []ExecutionMode{Parallel, Sequential} {
		for want, setup := range map[string]func(*Agent){
			"hook":       func(a *Agent) { a.opts.Loop.AfterToolCall = []AfterToolCallHook{afterTool} },
			"subscriber": func(a *Agent) { a.Subscribe(onToolEnd) },
		} {
			t.Run(string(mode)+" "+want, func(t *testing.T) {
				s := &scripted{replies: []Message{
					{Content: []provider.Part{toolCall("1", "echo", `{"text":"a"}`), toolCall("2", "echo", `{"text":"b"}`)}, StopReason: StopToolUse},
				}}
				a := New(Options{Model: fakeModel{}, Tools: []Tool{echoTool}, Loop: LoopConfig{Stream: s.fn, ToolExecution: mode}})
				setup(a)
				defer func() {
					if r := recover(); r != want {
						t.Errorf("recovered %v, want %q", r, want)
					}
					if a.IsStreaming() {
						t.Error("the agent is still busy")
					}
				}()
				_, _ = a.Prompt(context.Background(), "go")
			})
		}
	}
}
