package minyan

import (
	"fmt"
	"slices"
	"strings"
)

// Plugin is a set of tools, hooks and instructions that belong together. Add it with
// Options.Plugins. Every field is optional.
//
// A plugin that keeps state between calls usually comes from a function that returns a new Plugin,
// so that each agent has its own state. Tools can run in parallel: guard what they share.
type Plugin struct {
	// Name says which plugin an error is about.
	Name string
	// SystemPrompt is added after the agent's own system prompt, separated by a blank line.
	SystemPrompt string
	// Tools are added after the agent's own tools. Names must be unique across all of them.
	Tools []Tool

	// The hooks are those of LoopConfig. In each list the plugins' hooks run first, in the order
	// of Options.Plugins, and the app's own hooks in Options.Loop run last.
	BeforeToolCall      []BeforeToolCallHook
	AfterToolCall       []AfterToolCallHook
	TransformContext    []TransformContextHook
	FinishTurn          []FinishTurnHook
	PrepareNextTurn     []PrepareNextTurnHook
	GetSteeringMessages []GetMessagesHook
	GetFollowUpMessages []GetMessagesHook

	// WrapStream wraps the model call. It sees the finished request, after all hooks and the
	// conversion for the vendor, and the whole reply, so it fits logging, limits and fallbacks. It
	// also sees the calls that write compaction summaries. The first plugin's wrapper is the
	// outermost; the last one is closest to the model.
	WrapStream func(next StreamFn) StreamFn

	// WrapToolCall wraps the execution of every tool, see LoopConfig.WrapToolCall. The first
	// plugin's wrapper is the outermost; the app's own in Options.Loop is closest to the tool.
	WrapToolCall func(next ToolCallFn) ToolCallFn

	// OnEvent receives every event, before the listeners added with Agent.Subscribe.
	OnEvent func(Event)
}

// addHooks returns cfg with the plugins' hooks ahead of its own and their wrappers around its Stream.
func addHooks(cfg LoopConfig, plugins []Plugin) LoopConfig {
	var all Plugin
	for _, p := range plugins {
		all.BeforeToolCall = append(all.BeforeToolCall, p.BeforeToolCall...)
		all.AfterToolCall = append(all.AfterToolCall, p.AfterToolCall...)
		all.TransformContext = append(all.TransformContext, p.TransformContext...)
		all.FinishTurn = append(all.FinishTurn, p.FinishTurn...)
		all.PrepareNextTurn = append(all.PrepareNextTurn, p.PrepareNextTurn...)
		all.GetSteeringMessages = append(all.GetSteeringMessages, p.GetSteeringMessages...)
		all.GetFollowUpMessages = append(all.GetFollowUpMessages, p.GetFollowUpMessages...)
	}
	cfg.BeforeToolCall = append(all.BeforeToolCall, cfg.BeforeToolCall...)
	cfg.AfterToolCall = append(all.AfterToolCall, cfg.AfterToolCall...)
	cfg.TransformContext = append(all.TransformContext, cfg.TransformContext...)
	cfg.FinishTurn = append(all.FinishTurn, cfg.FinishTurn...)
	cfg.PrepareNextTurn = append(all.PrepareNextTurn, cfg.PrepareNextTurn...)
	cfg.GetSteeringMessages = append(all.GetSteeringMessages, cfg.GetSteeringMessages...)
	cfg.GetFollowUpMessages = append(all.GetFollowUpMessages, cfg.GetFollowUpMessages...)
	for _, p := range slices.Backward(plugins) {
		if p.WrapStream != nil {
			if cfg.Stream == nil {
				cfg.Stream = GoaiStream
			}
			cfg.Stream = p.WrapStream(cfg.Stream)
		}
		if outer, inner := p.WrapToolCall, cfg.WrapToolCall; outer != nil {
			cfg.WrapToolCall = func(next ToolCallFn) ToolCallFn {
				if inner != nil {
					next = inner(next)
				}
				return outer(next)
			}
		}
	}
	return cfg
}

// addPlugins returns c with the plugins' system prompts and tools after its own. It fails when two
// tools share a name: the model could only ever call the first.
func addPlugins(c Context, plugins []Plugin) (Context, error) {
	c.Tools = slices.Clone(c.Tools)
	for i, t := range c.Tools {
		if _, taken := findTool(c.Tools[:i], t.Name); taken {
			return c, fmt.Errorf("there are two tools named %q", t.Name)
		}
	}
	for _, p := range plugins {
		if strings.TrimSpace(p.SystemPrompt) != "" {
			if c.SystemPrompt != "" {
				c.SystemPrompt += "\n\n"
			}
			c.SystemPrompt += p.SystemPrompt
		}
		for _, t := range p.Tools {
			if _, taken := findTool(c.Tools, t.Name); taken {
				return c, fmt.Errorf("plugin %q: there is already a tool named %q", p.Name, t.Name)
			}
			c.Tools = append(c.Tools, t)
		}
	}
	return c, nil
}
