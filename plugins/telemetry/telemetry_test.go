package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

type noArgs struct{}

func calls(names ...string) minyan.Message {
	m := minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopToolUse}
	for _, n := range names {
		m.Content = append(m.Content, provider.Part{Type: provider.PartToolCall, ToolCallID: "id_" + n, ToolName: n, ToolInput: json.RawMessage(`{}`)})
	}
	return m
}

func script(replies ...minyan.Message) minyan.StreamFn {
	return func(_ context.Context, _ provider.LanguageModel, _ minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
		m := replies[0]
		replies = replies[1:]
		m.Usage = provider.Usage{InputTokens: 10, CacheReadTokens: 100, CacheWriteTokens: 1000, OutputTokens: 5}
		on(minyan.StreamEvent{Type: minyan.StreamStart, Partial: &m})
		on(minyan.StreamEvent{Type: minyan.StreamTextDelta, Delta: "x", Partial: &m})
		return m
	}
}

func recorder() (*tracetest.SpanRecorder, trace.TracerProvider) {
	r := tracetest.NewSpanRecorder()
	return r, sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(r))
}

// tree maps each span to the names from the root down to it.
func tree(t *testing.T, r *tracetest.SpanRecorder) map[string][]sdktrace.ReadOnlySpan {
	t.Helper()
	if s, e := len(r.Started()), len(r.Ended()); s != e {
		t.Errorf("%d spans started, %d ended", s, e)
	}
	byID := map[trace.SpanID]sdktrace.ReadOnlySpan{}
	for _, s := range r.Ended() {
		byID[s.SpanContext().SpanID()] = s
	}
	out := map[string][]sdktrace.ReadOnlySpan{}
	for _, s := range r.Ended() {
		path := s.Name()
		for p, ok := byID[s.Parent().SpanID()]; ok; p, ok = byID[p.Parent().SpanID()] {
			path = p.Name() + " > " + path
		}
		out[path] = append(out[path], s)
	}
	return out
}

func attr(s sdktrace.ReadOnlySpan, key string) string {
	for _, a := range s.Attributes() {
		if string(a.Key) == key {
			return a.Value.Emit()
		}
	}
	return ""
}

func TestTree(t *testing.T) {
	r, tp := recorder()
	sub := minyan.New(minyan.Options{Model: anthropic.Chat("small"), Plugins: []minyan.Plugin{New(Options{TracerProvider: tp, AgentName: "sub"})},
		Loop: minyan.LoopConfig{Stream: script(minyan.Assistant("sub reply"))}})
	tools := []minyan.Tool{
		minyan.NewTool("ask", "", func(ctx context.Context, _ noArgs) (string, error) {
			m, err := sub.Prompt(ctx, "sub question")
			return m.Text(), err
		}),
		minyan.NewTool("query", "", func(ctx context.Context, _ noArgs) (string, error) {
			_, span := tp.Tracer("db").Start(ctx, "SELECT")
			span.End()
			return "", errors.New("secret table missing")
		}),
		minyan.NewTool("blocked", "", func(context.Context, noArgs) (string, error) { return "", nil }),
	}
	a := minyan.New(minyan.Options{Model: anthropic.Chat("big"), SystemPrompt: "secret prompt", Tools: tools,
		Plugins: []minyan.Plugin{New(Options{TracerProvider: tp, AgentName: "main", ConversationID: "c1", Provider: "anthropic"})},
		Loop: minyan.LoopConfig{Stream: script(calls("ask", "query", "blocked"), minyan.Assistant("secret reply")),
			BeforeToolCall: []minyan.BeforeToolCallHook{func(_ context.Context, c minyan.ToolCallContext) *minyan.BeforeToolCallResult {
				if c.ToolCall.Name == "blocked" {
					return minyan.Block("secret reason")
				}
				return nil
			}}}})
	ctx, request := tp.Tracer("app").Start(context.Background(), "POST /chat")
	if _, err := a.Prompt(ctx, "secret question"); err != nil {
		t.Fatal(err)
	}
	request.End()

	spans := tree(t, r)
	const run = "POST /chat > invoke_agent main"
	want := map[string]int{"POST /chat": 1, run: 1, run + " > chat big": 2,
		run + " > execute_tool ask": 1, run + " > execute_tool query": 1, run + " > execute_tool blocked": 1,
		run + " > execute_tool query > SELECT":                      1,
		run + " > execute_tool ask > invoke_agent sub":              1,
		run + " > execute_tool ask > invoke_agent sub > chat small": 1}
	for path, n := range want {
		if len(spans[path]) != n {
			t.Errorf("%d of %q, want %d", len(spans[path]), path, n)
		}
	}
	if len(spans) != len(want) {
		t.Errorf("unexpected spans: %v", spans)
	}
	if t.Failed() {
		t.FailNow()
	}

	chat := spans[run+" > chat big"][0]
	for key, v := range map[string]string{"gen_ai.operation.name": "chat", "gen_ai.provider.name": "anthropic", "gen_ai.request.model": "big",
		"gen_ai.conversation.id": "c1", "gen_ai.response.finish_reasons": `["tool_call"]`, "gen_ai.usage.input_tokens": "1110",
		"gen_ai.usage.cache_read.input_tokens": "100", "gen_ai.usage.cache_write.input_tokens": "1000", "gen_ai.usage.output_tokens": "5"} {
		if got := attr(chat, key); got != v {
			t.Errorf("chat %s = %q, want %q", key, got, v)
		}
	}
	if chat.SpanKind() != trace.SpanKindClient || attr(chat, "gen_ai.response.time_to_first_chunk") == "" {
		t.Errorf("chat: kind %v, attributes %v", chat.SpanKind(), chat.Attributes())
	}
	if got := attr(spans[run][0], "gen_ai.usage.input_tokens"); got != "2220" {
		t.Errorf("the run's input tokens: %s", got)
	}
	for name, failed := range map[string]bool{"ask": false, "query": true, "blocked": true} {
		s := spans[run+" > execute_tool "+name][0]
		if (s.Status().Code == codes.Error) != failed || (attr(s, "error.type") != "") != failed || attr(s, "gen_ai.tool.call.id") != "id_"+name {
			t.Errorf("%s: status %v, attributes %v", name, s.Status(), s.Attributes())
		}
	}
	for _, s := range r.Ended() {
		for _, a := range append(s.Attributes(), attribute.String("status", s.Status().Description)) {
			if strings.Contains(a.Value.Emit(), "secret") {
				t.Errorf("%s records content without CaptureContent: %s", s.Name(), a.Key)
			}
		}
	}
}

func TestCaptureContent(t *testing.T) {
	r, tp := recorder()
	echo := minyan.NewTool("echo", "", func(context.Context, noArgs) (string, error) { return "echoed", nil })
	a := minyan.New(minyan.Options{Model: anthropic.Chat("m"), SystemPrompt: "Be nice.", Tools: []minyan.Tool{echo},
		Plugins: []minyan.Plugin{New(Options{TracerProvider: tp, CaptureContent: true})},
		Loop:    minyan.LoopConfig{Stream: script(calls("echo"), minyan.Assistant("done"))}})
	if _, err := a.Prompt(context.Background(), "hi", minyan.Image("image/png", []byte("PIXELS"))); err != nil {
		t.Fatal(err)
	}
	spans := tree(t, r)
	last, tool := spans["invoke_agent > chat m"][1], spans["invoke_agent > execute_tool echo"][0]
	for _, c := range []struct {
		span      sdktrace.ReadOnlySpan
		key, want string
	}{
		{last, "gen_ai.system_instructions", `[{"type":"text","content":"Be nice."}]`},
		{last, "gen_ai.input.messages", `[{"role":"user","parts":[{"type":"text","content":"hi"},{"type":"blob","mime_type":"image/png"}]},` +
			`{"role":"assistant","parts":[{"type":"tool_call","id":"id_echo","name":"echo","arguments":{}}]},` +
			`{"role":"tool","parts":[{"type":"tool_call_response","id":"id_echo","response":"echoed"}]}]`},
		{last, "gen_ai.output.messages", `[{"role":"assistant","parts":[{"type":"text","content":"done"}]}]`},
		{tool, "gen_ai.tool.call.arguments", `{}`},
		{tool, "gen_ai.tool.call.result", `echoed`},
	} {
		if got := attr(c.span, c.key); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.key, got, c.want)
		}
	}
}

func TestFailedRuns(t *testing.T) {
	for reason, errorType := range map[minyan.StopReason]string{minyan.StopError: "_OTHER", minyan.StopAborted: "aborted"} {
		r, tp := recorder()
		a := minyan.New(minyan.Options{Model: anthropic.Chat("m"), Plugins: []minyan.Plugin{New(Options{TracerProvider: tp})},
			Loop: minyan.LoopConfig{Stream: script(
				minyan.Message{Role: minyan.RoleAssistant, StopReason: reason, ErrorMessage: "overloaded"}, minyan.Assistant("ok"))}})
		if _, err := a.Prompt(context.Background(), "hi"); err == nil {
			t.Fatal("want an error")
		}
		if _, err := a.Prompt(context.Background(), "again"); err != nil {
			t.Fatal(err)
		}
		spans := tree(t, r)
		for _, path := range []string{"invoke_agent", "invoke_agent > chat m"} {
			s := spans[path]
			if len(s) != 2 || s[0].Status().Code != codes.Error || s[0].Status().Description != "overloaded" ||
				attr(s[0], "error.type") != errorType || s[1].Status().Code != codes.Unset {
				t.Errorf("%s, %s: %+v", reason, path, s)
			}
		}
		if s := spans["invoke_agent"]; len(s) == 2 && s[0].SpanContext().TraceID() == s[1].SpanContext().TraceID() {
			t.Error("two runs share a trace")
		}
	}
}

func TestCompactOutsideRun(t *testing.T) {
	r, tp := recorder()
	long := strings.Repeat("word ", 2000)
	a := minyan.New(minyan.Options{Model: anthropic.Chat("m"), Plugins: []minyan.Plugin{New(Options{TracerProvider: tp})},
		Messages: []minyan.Message{minyan.User(long), minyan.Assistant(long), minyan.User(long), minyan.Assistant("ok")},
		Loop:     minyan.LoopConfig{Compaction: minyan.Compaction{ContextWindow: 5000}, Stream: script(minyan.Assistant("summary"))}})
	if err := a.Compact(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	spans := tree(t, r)
	if s := spans["chat m"]; len(spans) != 1 || len(s) != 1 || attr(s[0], "minyan.compaction") != "true" {
		t.Errorf("got %v", spans)
	}
}
