package minyan

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/azure"
	"github.com/zendev-sh/goai/provider/bedrock"
	"github.com/zendev-sh/goai/provider/google"
	"github.com/zendev-sh/goai/provider/ollama"
	"github.com/zendev-sh/goai/provider/openai"
	"github.com/zendev-sh/goai/provider/openrouter"
	"github.com/zendev-sh/goai/provider/vertex"
	"github.com/zendev-sh/goai/provider/xai"
)

// refusal is an HTTP transport that keeps the last request body and answers with an error status.
type refusal struct {
	status int
	body   map[string]any
}

func (r *refusal) RoundTrip(req *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	r.body = nil
	if err := json.Unmarshal(raw, &r.body); err != nil {
		return nil, err
	}
	w := httptest.NewRecorder()
	w.WriteHeader(r.status)
	_, _ = w.WriteString(`{"error":{"message":"no"}}`)
	return w.Result(), nil
}

// The defaults are checked in the requests goai really sends, for each vendor's own model type.
func TestDefaultThinking(t *testing.T) {
	r := &refusal{status: 400}
	c := &http.Client{Transport: r}
	claude := func(id string) Model {
		return anthropic.Chat(id, anthropic.WithAPIKey("x"), anthropic.WithHTTPClient(c))
	}
	gemini := func(id string) Model { return google.Chat(id, google.WithAPIKey("x"), google.WithHTTPClient(c)) }
	gpt := func(id string) Model { return openai.Chat(id, openai.WithAPIKey("x"), openai.WithHTTPClient(c)) }
	router := func(id string) Model {
		return openrouter.Chat(id, openrouter.WithAPIKey("x"), openrouter.WithHTTPClient(c))
	}
	onBedrock := func(id string) Model {
		return bedrock.Chat(id, bedrock.WithBearerToken("x"), bedrock.WithRegion("us-east-1"), bedrock.WithHTTPClient(c))
	}
	onVertex := vertex.Chat("gemini-3.8-flash", vertex.WithAPIKey("x"), vertex.WithHTTPClient(c))
	onAzure := func(id string) Model {
		return azure.Chat(id, azure.WithAPIKey("x"), azure.WithEndpoint("https://x.openai.azure.com"), azure.WithHTTPClient(c))
	}
	grok := xai.Chat("grok-4.7", xai.WithAPIKey("x"), xai.WithHTTPClient(c))
	local := func(id string) Model { return ollama.Chat(id, ollama.WithHTTPClient(c)) }

	// Claude 5.1 and later are also told to leave out thinking that no longer fits.
	const adaptive = `{"output_config":{"effort":"high"},"thinking":{"block_binding":{"prefix_mismatch_behavior":"drop_block"},"display":"summarized","type":"adaptive"}}`
	const adaptive46 = `{"output_config":{"effort":"high"},"thinking":{"display":"summarized","type":"adaptive"}}`
	const dropping = `{"thinking":{"block_binding":{"prefix_mismatch_behavior":"drop_block"},"type":"adaptive"}}`
	for _, tt := range []struct {
		name  string
		model Model
		level ThinkingLevel
		opts  StreamOptions
		want  string // the parts of the request about reasoning
	}{
		{"claude", claude("claude-opus-5-6"), ThinkingHigh, StreamOptions{}, adaptive},
		{"claude 4.6", claude("claude-sonnet-4-6"), ThinkingHigh, StreamOptions{}, adaptive46},
		{"claude minimal", claude("claude-opus-5-6"), ThinkingMinimal, StreamOptions{}, strings.Replace(adaptive, "high", "low", 1)},
		{"claude off", claude("claude-opus-5-6"), ThinkingOff, StreamOptions{}, dropping},
		{"claude no level", claude("claude-opus-5-6"), "", StreamOptions{}, dropping},
		{"claude 5", claude("claude-opus-5"), "", StreamOptions{}, `{}`},
		{"claude without thinking", claude("claude-sonnet-5-5"), "", StreamOptions{ProviderOptions: map[string]any{"thinking": map[string]any{"type": "between_tools"}}},
			`{"thinking":{"type":"between_tools"}}`},
		{"claude, the app rather fails", claude("claude-opus-5-6"), "",
			StreamOptions{ProviderOptions: map[string]any{"thinking": map[string]any{"type": "adaptive", "blockBinding": map[string]any{"prefixMismatchBehavior": "error"}}}},
			`{"thinking":{"block_binding":{"prefix_mismatch_behavior":"error"},"type":"adaptive"}}`},
		{"old claude", claude("claude-haiku-4-5-20251001"), ThinkingHigh, StreamOptions{}, `{"thinking":{"budget_tokens":8192,"type":"enabled"}}`},
		{"old claude, dated", claude("claude-sonnet-4-20250514"), ThinkingMedium, StreamOptions{}, `{"thinking":{"budget_tokens":4096,"type":"enabled"}}`},
		{"old claude, small limit", claude("claude-haiku-4-5"), ThinkingHigh, StreamOptions{MaxOutputTokens: 4000}, `{"thinking":{"budget_tokens":2000,"type":"enabled"}}`},
		{"old claude, tiny limit", claude("claude-haiku-4-5"), ThinkingHigh, StreamOptions{MaxOutputTokens: 1000}, `{}`},
		{"older claude", claude("claude-3-5-haiku-20241022"), ThinkingHigh, StreamOptions{}, `{}`},
		{"claude on azure", onAzure("claude-opus-5-6"), ThinkingHigh, StreamOptions{}, adaptive},
		{"claude on bedrock", onBedrock("us.anthropic.claude-opus-5-6"), ThinkingHigh, StreamOptions{}, `{"additionalModelRequestFields":{"output_config":{"effort":"high"},"thinking":{"type":"adaptive"}}}`},
		{"old claude on bedrock", onBedrock("us.anthropic.claude-haiku-4-5-20251001-v1:0"), ThinkingLow, StreamOptions{}, `{"additionalModelRequestFields":{"thinking":{"budget_tokens":1024,"type":"enabled"}}}`},
		{"llama on bedrock", onBedrock("meta.llama4"), ThinkingHigh, StreamOptions{}, `{}`},
		{"gemini", gemini("gemini-3.8-flash"), ThinkingLow, StreamOptions{}, `{"generationConfig":{"thinkingConfig":{"includeThoughts":true,"thinkingLevel":"low"}}}`},
		{"gemini 4", gemini("gemini-4-argon"), ThinkingLow, StreamOptions{}, `{"generationConfig":{"thinkingConfig":{"includeThoughts":true,"thinkingLevel":"low"}}}`},
		{"gemini 2.5", gemini("gemini-2.5-pro"), ThinkingMedium, StreamOptions{}, `{"generationConfig":{"thinkingConfig":{"includeThoughts":true,"thinkingBudget":4096}}}`},
		{"gemini 2.0", gemini("gemini-2.0-flash"), ThinkingMedium, StreamOptions{}, `{}`},
		{"gemini with other options", gemini("gemini-3.8-flash"), ThinkingLow,
			StreamOptions{ProviderOptions: map[string]any{"google": map[string]any{"responseModalities": []string{"TEXT"}}}},
			`{"generationConfig":{"responseModalities":["TEXT"],"thinkingConfig":{"includeThoughts":true,"thinkingLevel":"low"}}}`},
		{"gemini on vertex", onVertex, ThinkingHigh, StreamOptions{}, `{"reasoning_effort":"high"}`},
		{"gpt", gpt("gpt-6.1-sol"), ThinkingMedium, StreamOptions{}, `{"reasoning":{"effort":"medium"}}`},
		{"gpt on azure", onAzure("gpt-5.6-sol"), ThinkingMedium, StreamOptions{}, `{"reasoning":{"effort":"medium"}}`},
		{"old gpt", gpt("gpt-4.1"), ThinkingMedium, StreamOptions{}, `{}`},
		{"grok", grok, ThinkingHigh, StreamOptions{}, `{"reasoning_effort":"high"}`},
		{"openrouter", router("anthropic/claude-opus-5.6"), ThinkingHigh, StreamOptions{}, `{"reasoning_effort":"high"}`},
		{"old gpt on openrouter", router("openai/gpt-4o"), ThinkingHigh, StreamOptions{}, `{}`},
		{"ollama", local("qwen3"), ThinkingHigh, StreamOptions{}, `{"think":true}`},
		{"ollama gpt-oss", local("gpt-oss:20b"), ThinkingHigh, StreamOptions{}, `{"think":"high"}`},
		{"the app's options win", claude("claude-opus-5-6"), ThinkingHigh, StreamOptions{ProviderOptions: map[string]any{"effort": "max"}}, `{"output_config":{"effort":"max"},"thinking":{"block_binding":{"prefix_mismatch_behavior":"drop_block"},"type":"adaptive"}}`},
		{"the app's levels win", claude("claude-opus-5-6"), ThinkingHigh,
			StreamOptions{ThinkingOptions: func(l ThinkingLevel) map[string]any { return map[string]any{"effort": "x" + string(l)} }},
			`{"output_config":{"effort":"xhigh"},"thinking":{"block_binding":{"prefix_mismatch_behavior":"drop_block"},"type":"adaptive"}}`},
		{"the app wants none", claude("claude-opus-5-6"), ThinkingHigh, StreamOptions{ThinkingOptions: func(ThinkingLevel) map[string]any { return nil }}, dropping},
	} {
		r.body = nil
		GoaiStream(context.Background(), tt.model, StreamRequest{
			Messages: DefaultConvertToLLM([]Message{User("hi")}), ThinkingLevel: tt.level, Options: tt.opts,
		}, func(StreamEvent) {})
		if r.body == nil {
			t.Errorf("%s: no request", tt.name)
			continue
		}
		got := map[string]any{}
		for _, k := range []string{"thinking", "output_config", "additionalModelRequestFields", "generationConfig", "reasoning", "reasoning_effort", "think"} {
			v := r.body[k]
			if m, ok := v.(map[string]any); ok && len(m) == 0 || v == nil || v == false {
				continue
			}
			got[k] = v
		}
		if b, _ := json.Marshal(got); string(b) != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, b, tt.want)
		}
	}
}

// transport answers requests by itself.
type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A cloud that doesn't know how to leave out old thinking is asked again without it.
func TestDroppingThinkingIsOptional(t *testing.T) {
	for _, tt := range []struct {
		message string
		calls   int
	}{
		{"thinking.adaptive.block_binding: Extra inputs are not permitted", 2},
		{"Unexpected value(s) `thinking-binding-controls-2026-08-01` for the `anthropic-beta` header", 2},
		{"max_tokens: too large", 1},
	} {
		var bodies []string
		c := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			bodies = append(bodies, string(b))
			w := httptest.NewRecorder()
			if strings.Contains(string(b), "block_binding") {
				w.WriteHeader(400)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": tt.message}})
				return w.Result(), nil
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.WriteString(`data: {"type":"message_start","message":{"id":"m","content":[],"usage":{}}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}

data: {"type":"content_block_stop","index":0}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{}}

data: {"type":"message_stop"}

`)
			return w.Result(), nil
		})}
		m := anthropic.Chat("claude-opus-5-6", anthropic.WithAPIKey("x"), anthropic.WithHTTPClient(c))
		reply, err := New(Options{Model: m}).Prompt(context.Background(), "hi")
		if len(bodies) != tt.calls || (tt.calls == 2) != (err == nil && reply.Text() == "Hello") {
			t.Errorf("%s: %d requests, %q, %v", tt.message, len(bodies), reply.Text(), err)
		}
	}
}

// PromptAs wraps the model, which must not hide the vendor.
func TestThinkingWithOutput(t *testing.T) {
	r := &refusal{status: 400}
	c := &http.Client{Transport: r}
	type answer struct {
		OK bool `json:"ok"`
	}
	for want, m := range map[string]Model{
		`"effort":"high"`:           anthropic.Chat("claude-opus-5-6", anthropic.WithAPIKey("x"), anthropic.WithHTTPClient(c)),
		`"reasoning_effort":"high"`: openrouter.Chat("z-ai/glm-5.4", openrouter.WithAPIKey("x"), openrouter.WithHTTPClient(c)),
	} {
		_, _ = PromptAs[answer](context.Background(), New(Options{Model: m, ThinkingLevel: ThinkingHigh}), "hi")
		if b, _ := json.Marshal(r.body); !strings.Contains(string(b), want) || !strings.Contains(string(b), `"json_schema"`) {
			t.Errorf("request %s lacks %s or the schema", b, want)
		}
	}
}

func TestAPIErrors(t *testing.T) {
	r := &refusal{status: 401}
	a := New(Options{Model: anthropic.Chat("claude-opus-5-6", anthropic.WithAPIKey("x"), anthropic.WithHTTPClient(&http.Client{Transport: r}))})
	reply, err := a.Prompt(context.Background(), "hi")
	var api *APIError
	var failed *RunError
	if !errors.As(err, &api) || api.StatusCode != 401 || !errors.As(err, &failed) || failed.Reason != StopError || err.Error() != "no" {
		t.Fatalf("a bad key returned %#v", err)
	}
	if b, _ := json.Marshal(reply); reply.Err == nil || strings.Contains(string(b), `"Err"`) {
		t.Fatalf("reply %s with the error %v", b, reply.Err)
	}

	// The vendor's words need not be ones that IsOverflow knows.
	s := &scripted{replies: []Message{{StopReason: StopError, ErrorMessage: "too big", Err: &ContextOverflowError{Message: "too big"}}}}
	if m := s.replies[0]; !isOverflow(m) {
		t.Fatal("a typed overflow was not recognized")
	}
	var tooLong *ContextOverflowError
	if _, err := New(Options{Model: fakeModel{}, Loop: LoopConfig{Stream: s.fn}}).Prompt(context.Background(), "hi"); !errors.As(err, &tooLong) {
		t.Fatalf("an overflow returned %v", err)
	}
}

func TestContentFilter(t *testing.T) {
	ran := false
	tool := echoTool
	tool.Execute = func(context.Context, string, json.RawMessage, func(ToolResult)) (ToolResult, error) {
		ran = true
		return ToolResult{}, nil
	}
	a := New(Options{Tools: []Tool{tool}, Model: &chunkModel{calls: [][]provider.StreamChunk{{
		{Type: provider.ChunkText, Text: "Well, "},
		{Type: provider.ChunkToolCall, ToolCallID: "1", ToolName: "echo", ToolInput: `{"text":"x"}`},
		{Type: provider.ChunkFinish, FinishReason: provider.FinishContentFilter, Usage: provider.Usage{OutputTokens: 3}},
	}}}})
	reply, err := a.Prompt(context.Background(), "hi")
	if !errors.Is(err, ErrContentFilter) || reply.StopReason != StopError || reply.ErrorMessage == "" {
		t.Fatalf("a blocked reply returned %v and %+v", err, reply)
	}
	if ran || reply.Text() != "Well, " || reply.Usage.OutputTokens != 3 {
		t.Fatalf("tool ran: %v, reply %+v", ran, reply)
	}
}
