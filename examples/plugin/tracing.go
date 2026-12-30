package main

import (
	"context"
	"crypto/rand"
	"log/slog"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
)

// Tracing logs everything an agent does. With a slog.JSONHandler every line is one JSON object:
//
//	run start
//	llm request   system prompt, tools and messages exactly as they are handed to the provider library
//	llm response  content, tokens, time to the first token and in total, stop reason, error
//	tool start    arguments
//	tool end      result, duration, whether it failed
//	run end       totals of the run
//
// "run" ties the lines of one run together and "call" a response to its request. The model calls that
// write compaction summaries are logged too, with "compaction": true.
//
// List it last: it then logs what is really sent, and no calls that another plugin answers itself.
// The log holds whole conversations, attached files included, so treat it like user data.
func Tracing(log *slog.Logger) minyan.Plugin {
	// The agent delivers one event at a time and makes one model call at a time, so no lock.
	var (
		run        = log
		began      time.Time
		calls      int
		total      provider.Usage
		compacting bool
	)

	onEvent := func(e minyan.Event) {
		switch e.Type {
		case minyan.EventAgentStart:
			run, began, calls, total = log.With("run", rand.Text()[:8]), time.Now(), 0, provider.Usage{}
			run.Info("run start")
		case minyan.EventToolStart:
			run.Info("tool start", "tool", e.ToolName, "id", e.ToolCallID, "args", e.Args)
		case minyan.EventToolEnd:
			attrs := []any{"tool", e.ToolName, "id", e.ToolCallID, "failed", e.IsError, "result", e.Result.Content}
			if e.DurationMs != nil { // nil when the tool never ran: blocked, or bad arguments
				attrs = append(attrs, "duration_ms", *e.DurationMs)
			}
			run.Info("tool end", attrs...)
		case minyan.EventCompactionStart, minyan.EventCompactionEnd:
			compacting = e.Type == minyan.EventCompactionStart
		case minyan.EventAgentEnd:
			attrs := []any{"duration_ms", time.Since(began).Milliseconds(), "calls", calls, usage(total)}
			if n := len(e.Messages); n > 0 && e.Messages[n-1].ErrorMessage != "" {
				attrs = append(attrs, "error", e.Messages[n-1].ErrorMessage)
			}
			run.Info("run end", attrs...)
		}
	}

	wrap := func(next minyan.StreamFn) minyan.StreamFn {
		return func(ctx context.Context, m provider.LanguageModel, req minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
			calls++
			call := run.With("call", calls)
			if compacting {
				call = call.With("compaction", true)
			}
			call.Info("llm request", "model", m.ModelID(), "thinking", req.ThinkingLevel,
				"system", req.SystemPrompt, "tools", toolNames(req.Tools), "messages", messages(req.Messages))

			start := time.Now()
			var first time.Duration
			reply := next(ctx, m, req, func(e minyan.StreamEvent) {
				if first == 0 && e.Type != minyan.StreamStart && e.Type != minyan.StreamDone && e.Type != minyan.StreamError {
					first = time.Since(start)
				}
				on(e)
			})

			u := reply.Usage
			total.InputTokens += u.InputTokens
			total.OutputTokens += u.OutputTokens
			total.ReasoningTokens += u.ReasoningTokens
			total.CacheReadTokens += u.CacheReadTokens
			total.CacheWriteTokens += u.CacheWriteTokens
			attrs := []any{"model", reply.Model, "stop", reply.StopReason, "duration_ms", time.Since(start).Milliseconds(),
				"first_token_ms", first.Milliseconds(), usage(u), "content", reply.Content}
			if reply.ErrorMessage != "" {
				attrs = append(attrs, "error", reply.ErrorMessage)
			}
			call.Info("llm response", attrs...)
			return reply
		}
	}

	return minyan.Plugin{Name: "tracing", OnEvent: onEvent, WrapStream: wrap}
}

func usage(u provider.Usage) slog.Attr {
	return slog.Group("usage", "input", u.InputTokens, "output", u.OutputTokens, "reasoning", u.ReasoningTokens,
		"cache_read", u.CacheReadTokens, "cache_write", u.CacheWriteTokens)
}

// message gives provider.Message a compact JSON form.
type message struct {
	Role            provider.Role  `json:"role"`
	Content         minyan.Parts   `json:"content"`
	ProviderOptions map[string]any `json:"providerOptions,omitempty"`
}

func messages(msgs []provider.Message) []message {
	out := make([]message, len(msgs))
	for i, m := range msgs {
		out[i] = message{m.Role, m.Content, m.ProviderOptions}
	}
	return out
}

func toolNames(tools []minyan.Tool) []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = t.Name
	}
	return out
}
