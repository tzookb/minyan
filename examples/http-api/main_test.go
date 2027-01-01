package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
)

// script calls the weather tool, then answers with what the tool said.
func script(_ context.Context, _ provider.LanguageModel, req minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
	last := req.Messages[len(req.Messages)-1]
	if last.Role != provider.RoleTool {
		m := minyan.Assistant("", provider.Part{Type: provider.PartToolCall, ToolCallID: "1", ToolName: "get_weather", ToolInput: json.RawMessage(`{"city":"Lisbon"}`)})
		m.StopReason = minyan.StopToolUse
		return m
	}
	m := minyan.Assistant(last.Content[0].ToolOutput)
	on(minyan.StreamEvent{Type: "start", Partial: &m})
	on(minyan.StreamEvent{Type: "text_delta", Delta: m.Text(), Partial: &m})
	return m
}

func broken(context.Context, provider.LanguageModel, minyan.StreamRequest, func(minyan.StreamEvent)) minyan.Message {
	return minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopError, ErrorMessage: "secret detail"}
}

func TestServer(t *testing.T) {
	const question, answer = `{"question":"umbrella?"}`, `"Light rain, 16°C in Lisbon"`
	for _, tt := range []struct {
		path, body string
		stream     minyan.StreamFn
		code       int
		want       string
	}{
		{"/ask", question, script, 200, `{"answer":` + answer + "}\n"},
		{"/ask", question, broken, 502, "the model did not answer\n"},
		{"/ask", `{}`, script, 400, `send {"question": "..."}` + "\n"},
		{"/ask/stream", question, script, 200, `data: {"tool":"get_weather"}` + "\n\n" + `data: {"text":` + answer + "}\n\n" + `data: {"done":true}` + "\n\n"},
		{"/ask/stream", question, broken, 200, `data: {"error":"the model did not answer"}` + "\n\n"},
	} {
		srv := httptest.NewServer(newServer(assistant.With(func(o *minyan.Options) { o.Loop.Stream = tt.stream })))
		res, err := http.Post(srv.URL+tt.path, "application/json", strings.NewReader(tt.body))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		srv.Close()
		if res.StatusCode != tt.code || string(b) != tt.want {
			t.Errorf("%s %s: %d %q, want %d %q", tt.path, tt.body, res.StatusCode, b, tt.code, tt.want)
		}
	}
}
