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
	"time"

	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/bedrock"
	"github.com/zendev-sh/goai/provider/google"
	"github.com/zendev-sh/goai/provider/openai"
)

type trip struct {
	City  string    `json:"city" desc:"Where to"`
	Days  int       `json:"days"`
	Mood  string    `json:"mood,omitempty" enum:"calm,busy"`
	Start time.Time `json:"start,omitzero"`
	Stops []struct {
		Name string `json:"name"`
	} `json:"stops,omitempty"`
}

func TestPromptAs(t *testing.T) {
	s := &scripted{replies: []Message{
		{Content: Parts{toolCall("1", "echo", `{"text":"hi"}`)}, StopReason: StopToolUse},
		// Claude can start over in a second text part.
		{Content: Parts{textPart(`{"city":"Por`), textPart(`{"city":"Lisbon","days":3,"stops":[{"name":"Belém"}]}`)}, StopReason: StopStop},
		{Content: Parts{textPart("You're welcome")}, StopReason: StopStop},
	}}
	a := New(Options{Model: &chunkModel{}, Tools: []Tool{echoTool}, Loop: LoopConfig{Stream: s.fn}})

	got, err := PromptAs[trip](context.Background(), a, "Plan a trip", Image("image/png", []byte("x")))
	if err != nil {
		t.Fatal(err)
	}
	if got.City != "Lisbon" || got.Days != 3 || len(got.Stops) != 1 || got.Stops[0].Name != "Belém" {
		t.Errorf("got %+v", got)
	}
	if n := len(s.requests[0].Messages[0].Content); n != 2 {
		t.Errorf("the prompt has %d parts, want text and image", n)
	}
	if n := len(a.Messages()); n != 4 {
		t.Errorf("transcript has %d messages, want 4", n)
	}

	if _, err := a.Prompt(context.Background(), "Thanks"); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{string(SchemaFor[trip]()), string(SchemaFor[trip]()), ""} {
		if got := string(s.requests[i].OutputSchema); got != want {
			t.Errorf("request %d has schema %q, want %q", i, got, want)
		}
	}
}

func TestPromptAsWrongReply(t *testing.T) {
	tests := []struct {
		name, text string
		stop       StopReason
		want       string
	}{
		{"declined", "I can't help with that.", StopStop, "not JSON: I can't help"},
		{"cut off", `{"city":"Lisbon","days":3}`, StopLength, "output token limit"},
		{"empty", " ", StopStop, "no text"},
		{"missing field", `{"city":"Lisbon"}`, StopStop, "required property 'days'"},
		{"wrong enum", `{"city":"Lisbon","days":3,"mood":"wild"}`, StopStop, "must be one of"},
		// Valid for the schema, but it does not fit the Go type.
		{"bad time", `{"city":"Lisbon","days":3,"start":"soon"}`, StopStop, "parsing time"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &scripted{replies: []Message{{Content: Parts{textPart(tt.text)}, StopReason: tt.stop}}}
			a := New(Options{Model: &chunkModel{}, Loop: LoopConfig{Stream: s.fn}})
			got, err := PromptAs[trip](context.Background(), a, "Plan a trip")
			var bad *OutputError
			if !errors.As(err, &bad) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want an OutputError with %q", err, tt.want)
			}
			if bad.Reply.Text() != tt.text || got.City != "" {
				t.Errorf("reply = %q, value = %+v", bad.Reply.Text(), got)
			}
		})
	}
}

func TestPromptAsFailedRun(t *testing.T) {
	a := New(Options{Model: &chunkModel{err: errors.New("401 unauthorized")}})
	_, err := PromptAs[trip](context.Background(), a, "Plan a trip")
	var failed *RunError
	if !errors.As(err, &failed) || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v, want the RunError", err)
	}
}

func TestPromptAsMaxTurns(t *testing.T) {
	s := &scripted{replies: []Message{{Content: Parts{toolCall("1", "echo", `{"text":"hi"}`)}, StopReason: StopToolUse}}}
	a := New(Options{Model: &chunkModel{}, Tools: []Tool{echoTool}, Loop: LoopConfig{Stream: s.fn, MaxTurns: 1}})
	if _, err := PromptAs[trip](context.Background(), a, "Plan a trip"); !errors.Is(err, ErrMaxTurns) {
		t.Fatalf("err = %v, want ErrMaxTurns", err)
	}
}

func TestPromptAsPanics(t *testing.T) {
	a := New(Options{Model: &chunkModel{}})
	ctx := context.Background()
	type inner struct{ Prices map[string]int }
	tests := []struct {
		name string
		fn   func()
		want string
	}{
		{"slice", func() { _, _ = PromptAs[[]string](ctx, a, "") }, "must be a struct"},
		{"map", func() { _, _ = PromptAs[struct{ In []*inner }](ctx, a, "") }, ".In.Prices: structured output can't have a map"},
		{"any", func() { _, _ = PromptAs[struct{ X any }](ctx, a, "") }, ".X: structured output needs a definite type"},
		{"raw", func() { _, _ = PromptAs[struct{ X json.RawMessage }](ctx, a, "") }, ".X: structured output needs a definite type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				msg, _ := recover().(string)
				if !strings.Contains(msg, tt.want) {
					t.Errorf("panic %q does not contain %q", msg, tt.want)
				}
			}()
			tt.fn()
		})
	}
}

// The summary of a compaction is free text, also in a PromptAs run.
func TestPromptAsCompaction(t *testing.T) {
	s := &scripted{replies: []Message{
		{Content: Parts{textPart("a summary")}, StopReason: StopStop},
		{Content: Parts{textPart(`{"city":"Lisbon","days":3}`)}, StopReason: StopStop},
	}}
	long := strings.Repeat("word ", 2000)
	a := New(Options{Model: &chunkModel{}, Messages: []Message{User(long), Assistant(long), User(long), Assistant("ok")},
		Loop: LoopConfig{Stream: s.fn, Compaction: Compaction{ContextWindow: 5000, ReserveTokens: 1000, KeepRecentTokens: 100}}})
	if _, err := PromptAs[trip](context.Background(), a, "Plan a trip"); err != nil {
		t.Fatal(err)
	}
	if len(s.requests) != 2 || s.requests[0].OutputSchema != nil || s.requests[1].OutputSchema == nil {
		t.Errorf("schemas are on the wrong requests: %d requests", len(s.requests))
	}
}

// The real providers have to put the schema in the request, and leave the choice of tools alone.
func TestOutputSchemaOnTheWire(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = nil
		_ = json.Unmarshal(b, &body)
		http.Error(w, `{"error":{"message":"stop here"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()

	at := func(path ...string) any {
		var v any = body
		for _, k := range path {
			m, _ := v.(map[string]any)
			v = m[k]
		}
		return v
	}
	tests := []struct {
		name  string
		model Model
		path  []string
	}{
		{"claude newer than goai's list", anthropic.Chat("claude-opus-5-6", anthropic.WithAPIKey("k"), anthropic.WithBaseURL(srv.URL)),
			[]string{"output_config", "format", "schema"}},
		{"claude on bedrock", bedrock.AnthropicChat("global.anthropic.claude-opus-5-6", bedrock.WithBearerToken("k"), bedrock.WithBaseURL(srv.URL)),
			[]string{"output_config", "format", "schema"}},
		{"openai", openai.Chat("gpt-5", openai.WithAPIKey("k"), openai.WithBaseURL(srv.URL)),
			[]string{"text", "format", "schema"}},
		{"gemini", google.Chat("gemini-3.8-flash", google.WithAPIKey("k"), google.WithBaseURL(srv.URL)),
			[]string{"generationConfig", "responseSchema"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := map[string]any{}
			a := New(Options{Model: tt.model, Tools: []Tool{echoTool}, Loop: LoopConfig{StreamOptions: StreamOptions{ProviderOptions: options}}})
			_, _ = PromptAs[trip](context.Background(), a, "Plan a trip")
			if at(append(tt.path, "properties", "city")...) == nil {
				t.Fatalf("no schema at %v in %v", tt.path, body)
			}
			if tools, _ := body["tools"].([]any); len(tools) != 1 {
				t.Errorf("tools = %v, want only echo", body["tools"])
			}
			if body["tool_choice"] != nil || body[claudeOutputMode] != nil {
				t.Errorf("unexpected fields in %v", body)
			}
			if len(options) != 0 {
				t.Errorf("the app's ProviderOptions were changed: %v", options)
			}
		})
	}

	t.Run("bedrock converse with tools", func(t *testing.T) {
		body = nil
		model := bedrock.Chat("amazon.nova-pro-v1:0", bedrock.WithBearerToken("k"), bedrock.WithBaseURL(srv.URL))
		a := New(Options{Model: model, Tools: []Tool{echoTool}})
		_, err := PromptAs[trip](context.Background(), a, "Plan a trip")
		if err == nil || !strings.Contains(err.Error(), "can't combine") || body != nil {
			t.Errorf("err = %v, request = %v", err, body)
		}
		a.SetTools(nil)
		_, _ = PromptAs[trip](context.Background(), a, "Plan a trip")
		if body == nil {
			t.Error("without tools the request should be sent")
		}
	})
}

// A whole reply through goai, with the schema on the request.
func TestPromptAsThroughGoai(t *testing.T) {
	m := &chunkModel{calls: [][]provider.StreamChunk{{
		{Type: provider.ChunkText, Text: `{"city":"Lis`},
		{Type: provider.ChunkText, Text: `bon","days":3}`},
		{Type: provider.ChunkFinish, FinishReason: provider.FinishStop},
	}}}
	got, err := PromptAs[trip](context.Background(), New(Options{Model: m}), "Plan a trip")
	if err != nil || got.City != "Lisbon" || got.Days != 3 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if f := m.params[0].ResponseFormat; f == nil || string(f.Schema) != string(SchemaFor[trip]()) {
		t.Errorf("response format = %+v", f)
	}
}
