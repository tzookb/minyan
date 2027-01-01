package minyan

import (
	"context"
	"iter"
	"maps"
	"slices"
)

// Definition describes an agent, one setting after the other. Start one with Define:
//
//	var support = minyan.Define(model).
//		System("You answer questions about orders. Be brief.").
//		Tools(findOrder, refund).
//		Temperature(0.2).
//		MaxTurns(20)
//
//	reply, err := support.Prompt(ctx, "Where is order 1042?") // one question, one answer
//	chat := support.New()                                     // a conversation that remembers
//
// A Definition is a value that never changes: every method returns a new one. So you can keep one in a
// package variable, use it from many goroutines, and derive others from it:
//
//	strict := support.Temperature(0)
//
// It is another way to write Options, with the same settings and defaults. What has no method of its
// own goes through With.
type Definition struct {
	// steps are applied in order to an empty Options, each time an agent is made. That way a
	// plugin that keeps state can be made anew for every agent.
	steps []func(*Options)
}

// Define starts the definition of an agent. Nothing else is set: it has no system prompt and no tools.
func Define(model Model) Definition { return Definition{}.Model(model) }

// With changes the Options of every agent made from the definition, for a setting that has no method.
// It runs once per agent, in the order of the calls, so later calls see what earlier ones set. Replace
// slices and maps or append to them, but don't write to their elements: agents can share those.
//
//	support.With(func(o *minyan.Options) { o.Loop.DeferredLoading = minyan.LoadInToolList })
func (d Definition) With(change func(*Options)) Definition {
	return Definition{steps: append(slices.Clip(d.steps), change)}
}

// Options returns the settings as New takes them.
func (d Definition) Options() Options {
	var o Options
	for _, step := range d.steps {
		step(&o)
	}
	return o
}

// Model replaces the model.
func (d Definition) Model(m Model) Definition {
	return d.With(func(o *Options) { o.Model = m })
}

// System sets the system prompt, replacing an earlier one.
func (d Definition) System(prompt string) Definition {
	return d.With(func(o *Options) { o.SystemPrompt = prompt })
}

// Tools adds tools to those already there.
func (d Definition) Tools(tools ...Tool) Definition {
	tools = slices.Clone(tools)
	return d.With(func(o *Options) { o.Tools = slices.Concat(o.Tools, tools) })
}

// Plugin adds a plugin, which create returns. It is called once for every agent, so that each has its own
// state:
//
//	d.Plugin(func() minyan.Plugin { return telemetry.New(telemetry.Options{AgentName: "support"}) })
func (d Definition) Plugin(create func() Plugin) Definition {
	return d.With(func(o *Options) { o.Plugins = append(slices.Clip(o.Plugins), create()) })
}

// Temperature sets how much the replies vary, usually from 0 to 1. See StreamOptions.Temperature for the
// models that don't take it.
func (d Definition) Temperature(t float64) Definition {
	return d.With(func(o *Options) { o.Loop.StreamOptions.Temperature = &t })
}

// MaxOutputTokens limits the length of each reply. One that hits it has StopReason StopLength.
func (d Definition) MaxOutputTokens(n int) Definition {
	return d.With(func(o *Options) { o.Loop.StreamOptions.MaxOutputTokens = n })
}

// Thinking sets how much the model reasons before it answers.
func (d Definition) Thinking(l ThinkingLevel) Definition {
	return d.With(func(o *Options) { o.ThinkingLevel = l })
}

// MaxTurns limits the replies the model may write for one prompt, see LoopConfig.MaxTurns.
func (d Definition) MaxTurns(n int) Definition {
	return d.With(func(o *Options) { o.Loop.MaxTurns = n })
}

// MaxRetries sets how often a model call that failed is tried again.
func (d Definition) MaxRetries(n int) Definition {
	return d.With(func(o *Options) { o.Loop.StreamOptions.MaxRetries = n })
}

// PromptCaching caches the system prompt and the conversation, see StreamOptions.PromptCaching.
func (d Definition) PromptCaching() Definition {
	return d.With(func(o *Options) { o.Loop.StreamOptions.PromptCaching = true })
}

// ContextWindow says how many tokens fit in the model. Older messages are then replaced by a summary
// when a conversation gets close to it, see Compaction.
func (d Definition) ContextWindow(tokens int) Definition {
	return d.With(func(o *Options) { o.Loop.Compaction.ContextWindow = tokens })
}

// ProviderOption sets an option of the vendor's own, sent as it is.
func (d Definition) ProviderOption(key string, value any) Definition {
	return d.With(func(o *Options) {
		all := maps.Clone(o.Loop.StreamOptions.ProviderOptions)
		if all == nil {
			all = map[string]any{}
		}
		all[key] = value
		o.Loop.StreamOptions.ProviderOptions = all
	})
}

// BeforeToolCall adds a hook that can block a tool call or change its arguments.
func (d Definition) BeforeToolCall(hook BeforeToolCallHook) Definition {
	return d.With(func(o *Options) { o.Loop.BeforeToolCall = append(slices.Clip(o.Loop.BeforeToolCall), hook) })
}

// AfterToolCall adds a hook that can change the result of a tool call.
func (d Definition) AfterToolCall(hook AfterToolCallHook) Definition {
	return d.With(func(o *Options) { o.Loop.AfterToolCall = append(slices.Clip(o.Loop.AfterToolCall), hook) })
}

// New makes an agent for one conversation. To go on with a saved one, pass its messages.
func (d Definition) New(messages ...Message) *Agent {
	o := d.Options()
	o.Messages = slices.Concat(o.Messages, messages)
	return New(o)
}

// Prompt asks a new agent one question and returns its answer, see Agent.Prompt. The conversation is
// gone afterwards: use New to ask more, or when tools need approval.
func (d Definition) Prompt(ctx context.Context, text string, attachments ...Part) (Message, error) {
	return d.New().Prompt(ctx, text, attachments...)
}

// Stream is Prompt as an iterator over the events of the run, see Agent.Stream.
func (d Definition) Stream(ctx context.Context, text string, attachments ...Part) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) { d.New().Stream(ctx, text, attachments...)(yield) }
}
