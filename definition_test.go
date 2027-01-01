package minyan

import (
	"context"
	"testing"

	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
)

func TestDefinitionNeverChanges(t *testing.T) {
	base := Define(anthropic.Chat("claude-opus-4-5")).System("a").Tools(echoTool).ProviderOption("x", 1)
	one := base.Temperature(0.1).Tools(Tool{Name: "one"}).ProviderOption("y", 2)
	two := base.System("b").Tools(Tool{Name: "two"}).MaxTurns(3)

	if o := base.Options(); o.SystemPrompt != "a" || len(o.Tools) != 1 || o.Loop.StreamOptions.Temperature != nil || len(o.Loop.StreamOptions.ProviderOptions) != 1 {
		t.Errorf("base changed: %+v", o)
	}
	if o := one.Options(); o.Tools[1].Name != "one" || *o.Loop.StreamOptions.Temperature != 0.1 || len(o.Loop.StreamOptions.ProviderOptions) != 2 || o.Loop.MaxTurns != 0 {
		t.Errorf("one = %+v", o)
	}
	if o := two.Options(); o.SystemPrompt != "b" || o.Tools[1].Name != "two" || o.Loop.MaxTurns != 3 {
		t.Errorf("two = %+v", o)
	}
}

func TestDefinitionSettings(t *testing.T) {
	o := Define(anthropic.Chat("m")).Thinking(ThinkingHigh).MaxOutputTokens(5).MaxRetries(6).PromptCaching().ContextWindow(7).
		BeforeToolCall(func(context.Context, ToolCallContext) *BeforeToolCallResult { return nil }).
		AfterToolCall(func(context.Context, ToolCallContext) *AfterToolCallResult { return nil }).
		With(func(o *Options) { o.Loop.ToolResultFiles = true }).Options()
	s := o.Loop.StreamOptions
	if o.ThinkingLevel != ThinkingHigh || s.MaxOutputTokens != 5 || s.MaxRetries != 6 || !s.PromptCaching ||
		o.Loop.Compaction.ContextWindow != 7 || len(o.Loop.BeforeToolCall) != 1 || len(o.Loop.AfterToolCall) != 1 || !o.Loop.ToolResultFiles {
		t.Errorf("options = %+v", o)
	}
}

func TestDefinitionMakesSeparateAgents(t *testing.T) {
	s := &scripted{replies: []Message{{Content: Parts{textPart("1")}}, {Content: Parts{textPart("2")}}, {Content: Parts{textPart("3")}}}}
	plugins := 0
	d := Define(anthropic.Chat("m")).Plugin(func() Plugin { plugins++; return Plugin{} }).
		With(func(o *Options) { o.Loop.Stream = s.fn })

	a := d.New(User("before"), Assistant("yes"))
	if _, err := a.Prompt(context.Background(), "hi"); err != nil || len(a.Messages()) != 4 {
		t.Fatalf("messages = %v, err = %v", a.Messages(), err)
	}
	reply, err := d.Prompt(context.Background(), "hi")
	if err != nil || reply.Text() != "2" || len(s.requests[1].Messages) != 1 {
		t.Errorf("reply = %q, err = %v, sent %d messages", reply.Text(), err, len(s.requests[1].Messages))
	}
	text := ""
	for e, err := range d.Stream(context.Background(), "hi") {
		if err != nil {
			t.Fatal(err)
		}
		text += e.TextDelta()
	}
	if text != "3" || plugins != 3 {
		t.Errorf("streamed %q, made %d plugins", text, plugins)
	}
}

func TestTakesTemperature(t *testing.T) {
	for id, want := range map[string]bool{
		"claude-opus-5-6": false, "global.anthropic.claude-opus-4-8": false, "claude-opus-4-7": false, "claude-fable-5-2": false,
		"claude-opus-4-6": true, "claude-haiku-4-5": true, "claude-sonnet-4-20250514": true,
		"gpt-6.3-astra": false, "openai/gpt-6.2-sol": false, "gpt-5": false, "gpt-5-mini": false, "o3": false, "o4-mini": false,
		"gpt-4o": true, "gpt-5-chat-latest": true, "gemini-3.8-flash": true, "llama3.2": true, "": true,
	} {
		if takesTemperature(id) != want {
			t.Errorf("takesTemperature(%q) = %v", id, !want)
		}
	}
}

type namedModel struct {
	*chunkModel
	id string
}

func (m namedModel) ModelID() string { return m.id }

func TestTemperatureIsLeftOutWhereRejected(t *testing.T) {
	for id, sent := range map[string]bool{"claude-opus-5-6": false, "llama3.2": true} {
		m := &chunkModel{calls: [][]provider.StreamChunk{{
			{Type: provider.ChunkText, Text: "ok"}, {Type: provider.ChunkFinish, FinishReason: provider.FinishStop}}}}
		if _, err := Define(namedModel{m, id}).Temperature(0.2).Prompt(context.Background(), "hi"); err != nil {
			t.Fatal(err)
		}
		if got := m.params[0].Temperature; (got != nil) != sent {
			t.Errorf("%s: temperature = %v", id, got)
		}
	}
}
