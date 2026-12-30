// Package telemetry reports what an agent does as OpenTelemetry traces, following the GenAI semantic
// conventions (https://github.com/open-telemetry/semantic-conventions-genai).
//
//	minyan.New(minyan.Options{Model: model, Plugins: []minyan.Plugin{
//		telemetry.New(telemetry.Options{AgentName: "support", Provider: "anthropic"}),
//	}})
//
// Every run becomes one tree of spans, below the span in the ctx passed to Agent.Prompt if there is one:
//
//	invoke_agent support
//	├── chat claude-opus-5-6
//	├── execute_tool get_weather
//	│   └── the tool's own spans, and the runs of agents it starts
//	└── chat claude-opus-5-6
//
// The package only creates spans. Your app sets up the OpenTelemetry SDK, which decides where they go.
package telemetry

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Options configure New. Every field is optional.
type Options struct {
	// TracerProvider creates the spans. Nil uses the global one, see otel.SetTracerProvider.
	TracerProvider trace.TracerProvider
	// AgentName tells your agents apart. It is part of the name of the run's span.
	AgentName string
	// ConversationID ties the runs of one conversation together.
	ConversationID string
	// Provider is the vendor that serves the model, as the conventions spell it: "anthropic",
	// "openai", "aws.bedrock", "gcp.gemini", "gcp.vertex_ai", ... The conventions require it, and a
	// model does not say what its vendor is, so set it. It is left out when empty.
	Provider string
	// CaptureContent also records the system prompt, messages, tool arguments and tool results. That
	// is whole conversations: treat the traces like user data. The data of attached files is never
	// recorded.
	CaptureContent bool
}

// New returns a plugin that traces an agent. It keeps the state of the current run, so call it once
// for every agent.
//
// List it last: it then times only the model and the tools, not the wrappers of other plugins.
//
// Without CaptureContent, the text of model errors is still recorded, and that of tool errors is not.
func New(o Options) minyan.Plugin {
	tp := o.TracerProvider
	if tp == nil {
		tp = otel.GetTracerProvider()
	}
	t := &tracer{Options: o, tracer: tp.Tracer("github.com/tzookb/minyan/plugins/telemetry")}
	return minyan.Plugin{
		Name:    "telemetry",
		OnEvent: t.onEvent,
		// Events carry no ctx, so the run's span starts at the first hook that has one.
		TransformContext: []minyan.TransformContextHook{func(ctx context.Context, msgs []minyan.Message) []minyan.Message {
			t.inRun(ctx)
			return msgs
		}},
		WrapStream:   t.wrapStream,
		WrapToolCall: t.wrapToolCall,
	}
}

// tracer needs no lock: its fields change only between tool calls, on the goroutine of the run.
type tracer struct {
	Options
	tracer trace.Tracer

	running    bool // between agent_start and agent_end
	began      time.Time
	run        trace.Span // nil until inRun starts it
	total      provider.Usage
	compacting bool
}

// inRun returns ctx with the run's span as the parent of new spans. It starts that span if needed. A
// compaction asked for with Agent.Compact is not part of a run and gets no such span.
func (t *tracer) inRun(ctx context.Context) context.Context {
	if !t.running {
		return ctx
	}
	if t.run == nil {
		_, t.run = t.tracer.Start(ctx, spanName("invoke_agent", t.AgentName), trace.WithTimestamp(t.began),
			trace.WithAttributes(t.common("invoke_agent")...))
	}
	return trace.ContextWithSpan(ctx, t.run)
}

func (t *tracer) onEvent(e minyan.Event) {
	switch e.Type {
	case minyan.EventAgentStart:
		t.running, t.began, t.run, t.total = true, time.Now(), nil, provider.Usage{}
	case minyan.EventAgentEnd:
		t.endRun(e.Messages)
	case minyan.EventCompactionStart, minyan.EventCompactionEnd:
		t.compacting = e.Type == minyan.EventCompactionStart
	case minyan.EventToolEnd:
		// A call that never ran (blocked, unknown tool, bad arguments) has no duration and did not
		// come through wrapToolCall.
		if e.DurationMs == nil && t.run != nil {
			_, span := t.startTool(trace.ContextWithSpan(context.Background(), t.run), e.ToolName, e.ToolCallID)
			span.SetAttributes(attribute.Bool("minyan.tool.executed", false))
			t.endTool(span, *e.Result, true)
		}
	}
}

func (t *tracer) endRun(added []minyan.Message) {
	t.running = false
	if t.run == nil {
		return
	}
	t.run.SetAttributes(usage(t.total)...)
	for i := len(added) - 1; i >= 0; i-- {
		if m := added[i]; m.Role == minyan.RoleAssistant {
			fail(t.run, m)
			break
		}
	}
	t.run.End()
	t.run = nil
}

func (t *tracer) wrapStream(next minyan.StreamFn) minyan.StreamFn {
	return func(ctx context.Context, m provider.LanguageModel, req minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
		attrs := append(t.common("chat"), attribute.String("gen_ai.request.model", m.ModelID()), attribute.Bool("gen_ai.request.stream", true))
		if t.Provider != "" {
			attrs = append(attrs, attribute.String("gen_ai.provider.name", t.Provider))
		}
		if n := req.Options.MaxOutputTokens; n > 0 {
			attrs = append(attrs, attribute.Int("gen_ai.request.max_tokens", n))
		}
		if v := req.Options.Temperature; v != nil {
			attrs = append(attrs, attribute.Float64("gen_ai.request.temperature", *v))
		}
		if req.ThinkingLevel != "" {
			attrs = append(attrs, attribute.String("gen_ai.request.reasoning.level", string(req.ThinkingLevel)))
		}
		if t.compacting {
			attrs = append(attrs, attribute.Bool("minyan.compaction", true))
		}
		start := time.Now()
		ctx, span := t.tracer.Start(t.inRun(ctx), spanName("chat", m.ModelID()), trace.WithTimestamp(start),
			trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
		defer span.End()
		capture := t.CaptureContent && span.IsRecording()
		if capture {
			if req.SystemPrompt != "" {
				span.SetAttributes(jsonAttr("gen_ai.system_instructions", []part{{Type: "text", Content: req.SystemPrompt}}))
			}
			span.SetAttributes(jsonAttr("gen_ai.input.messages", inputMessages(req.Messages)))
		}

		first := true
		reply := next(ctx, m, req, func(e minyan.StreamEvent) {
			if first && (e.Delta != "" || e.ToolName != "") {
				first = false
				span.SetAttributes(attribute.Float64("gen_ai.response.time_to_first_chunk", time.Since(start).Seconds()))
			}
			on(e)
		})

		u := reply.Usage
		t.total.InputTokens += u.InputTokens
		t.total.OutputTokens += u.OutputTokens
		t.total.ReasoningTokens += u.ReasoningTokens
		t.total.CacheReadTokens += u.CacheReadTokens
		t.total.CacheWriteTokens += u.CacheWriteTokens
		span.SetAttributes(usage(u)...)
		if reply.Model != "" {
			span.SetAttributes(attribute.String("gen_ai.response.model", reply.Model))
		}
		if r := finishReason(reply.StopReason); r != "" {
			span.SetAttributes(attribute.StringSlice("gen_ai.response.finish_reasons", []string{r}))
		}
		if capture && len(reply.Content) > 0 {
			span.SetAttributes(jsonAttr("gen_ai.output.messages", []message{{Role: "assistant", Parts: parts(reply.Content)}}))
		}
		fail(span, reply)
		return reply
	}
}

func (t *tracer) wrapToolCall(next minyan.ToolCallFn) minyan.ToolCallFn {
	return func(ctx context.Context, call minyan.ToolCall, onUpdate func(minyan.ToolResult)) (minyan.ToolResult, error) {
		ctx, span := t.startTool(t.inRun(ctx), call.Name, call.ID)
		if t.CaptureContent {
			span.SetAttributes(attribute.String("gen_ai.tool.call.arguments", string(call.Arguments)))
		}
		result, err := next(ctx, call, onUpdate)
		shown := result
		if err != nil {
			shown = minyan.TextResult(err.Error(), nil) // what the model is told
		}
		t.endTool(span, shown, err != nil || result.IsError)
		return result, err
	}
}

func (t *tracer) startTool(ctx context.Context, name, id string) (context.Context, trace.Span) {
	return t.tracer.Start(ctx, spanName("execute_tool", name), trace.WithAttributes(append(t.common("execute_tool"),
		attribute.String("gen_ai.tool.name", name),
		attribute.String("gen_ai.tool.type", "function"),
		attribute.String("gen_ai.tool.call.id", id))...))
}

func (t *tracer) endTool(span trace.Span, result minyan.ToolResult, failed bool) {
	if t.CaptureContent {
		span.SetAttributes(attribute.String("gen_ai.tool.call.result", minyan.Message{Content: result.Content}.Text()))
	}
	if failed {
		span.SetAttributes(attribute.String("error.type", "_OTHER"))
		span.SetStatus(codes.Error, "")
	}
	span.End()
}

// common returns the attributes that every span has.
func (t *tracer) common(operation string) []attribute.KeyValue {
	out := []attribute.KeyValue{attribute.String("gen_ai.operation.name", operation)}
	if t.AgentName != "" {
		out = append(out, attribute.String("gen_ai.agent.name", t.AgentName))
	}
	if t.ConversationID != "" {
		out = append(out, attribute.String("gen_ai.conversation.id", t.ConversationID))
	}
	return out
}

func spanName(operation, subject string) string { return strings.TrimSpace(operation + " " + subject) }

// fail marks span as failed if m is a failed or aborted reply.
func fail(span trace.Span, m minyan.Message) {
	switch m.StopReason {
	case minyan.StopError:
		span.SetAttributes(attribute.String("error.type", "_OTHER"))
	case minyan.StopAborted:
		span.SetAttributes(attribute.String("error.type", "aborted"))
	default:
		return
	}
	span.SetStatus(codes.Error, m.ErrorMessage)
}

func finishReason(r minyan.StopReason) string {
	switch r {
	case minyan.StopToolUse:
		return "tool_call"
	case minyan.StopAborted:
		return ""
	}
	return string(r)
}

// usage reports tokens the way the conventions count them: input includes what was read from and
// written to the cache, which goai counts separately.
func usage(u provider.Usage) []attribute.KeyValue {
	out := []attribute.KeyValue{
		attribute.Int("gen_ai.usage.input_tokens", u.InputTokens+u.CacheReadTokens+u.CacheWriteTokens),
		attribute.Int("gen_ai.usage.output_tokens", u.OutputTokens),
	}
	for _, v := range []struct {
		key string
		n   int
	}{
		{"gen_ai.usage.cache_read.input_tokens", u.CacheReadTokens},
		{"gen_ai.usage.cache_write.input_tokens", u.CacheWriteTokens},
		{"gen_ai.usage.reasoning.output_tokens", u.ReasoningTokens},
	} {
		if v.n > 0 {
			out = append(out, attribute.Int(v.key, v.n))
		}
	}
	return out
}

// message and part are the conventions' JSON form of a conversation.
type message struct {
	Role  string `json:"role"`
	Parts []part `json:"parts"`
}

type part struct {
	Type      string          `json:"type"`
	Content   string          `json:"content,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Response  string          `json:"response,omitempty"`
	MimeType  string          `json:"mime_type,omitempty"`
	URI       string          `json:"uri,omitempty"`
}

func inputMessages(msgs []provider.Message) []message {
	out := make([]message, len(msgs))
	for i, m := range msgs {
		out[i] = message{Role: string(m.Role), Parts: parts(m.Content)}
	}
	return out
}

func parts(in []minyan.Part) []part {
	out := make([]part, 0, len(in))
	for _, p := range in {
		switch p.Type {
		case provider.PartText:
			out = append(out, part{Type: "text", Content: p.Text})
		case provider.PartReasoning:
			out = append(out, part{Type: "reasoning", Content: p.Text})
		case provider.PartToolCall:
			args := p.ToolInput
			if !json.Valid(args) { // cut off by the token limit
				args, _ = json.Marshal(string(args))
			}
			out = append(out, part{Type: "tool_call", ID: p.ToolCallID, Name: p.ToolName, Arguments: args})
		case provider.PartToolResult:
			out = append(out, part{Type: "tool_call_response", ID: p.ToolCallID, Response: p.ToolOutput})
		case provider.PartImage, provider.PartFile:
			f := part{Type: "blob", MimeType: p.MediaType}
			if p.URL != "" && !strings.HasPrefix(p.URL, "data:") {
				f.Type, f.URI = "uri", p.URL
			}
			out = append(out, f)
		}
	}
	return out
}

// jsonAttr holds v as JSON text, since the attributes of a span cannot be nested.
func jsonAttr(key string, v any) attribute.KeyValue {
	b, _ := json.Marshal(v)
	return attribute.String(key, string(b))
}
