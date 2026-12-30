package chat

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/compat"
)

// local asks a made-up server of the OpenAI API with a weather tool on offer. It returns the reply, what
// was streamed, and the requests.
func local(t *testing.T, l Local, serve func(n int, body map[string]any) (status int, kind, reply string)) (minyan.Message, string, []map[string]any) {
	t.Helper()
	var requests []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		requests = append(requests, body)
		status, kind, reply := serve(len(requests), body)
		w.Header().Set("Content-Type", kind)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	defer srv.Close()
	model := compat.Chat("small", compat.WithBaseURL(srv.URL+"/v1"), compat.WithHTTPClient(&http.Client{Transport: LocalTransport(nil)}))
	return ask(l, model, &requests)
}

func ask(l Local, model minyan.Model, requests *[]map[string]any) (minyan.Message, string, []map[string]any) {
	weather := minyan.NewTool("get_weather", "Weather", func(context.Context, cityArgs) (string, error) { return "sunny", nil })
	file := minyan.Text("[Attached file: ...]")
	file.Filename = "12345678-note.txt"
	var streamed strings.Builder
	msg := l.Stream(context.Background(), model, minyan.StreamRequest{
		Tools: []minyan.Tool{weather},
		Messages: []provider.Message{
			{Role: provider.RoleUser, Content: []provider.Part{minyan.Text("hi")}},
			{Role: provider.RoleAssistant, Content: []provider.Part{{Type: provider.PartToolCall, ToolCallID: "1", ToolName: "get_weather", ToolInput: []byte(`{}`)}}},
			{Role: provider.RoleTool, Content: []provider.Part{{Type: provider.PartToolResult, ToolCallID: "1", ToolName: "get_weather", ToolOutput: "rain"}}},
			{Role: provider.RoleUser, Content: []provider.Part{file}},
		},
	}, func(e minyan.StreamEvent) {
		switch e.Type {
		case minyan.StreamThinkingDelta:
			streamed.WriteString("(" + e.Delta + ")")
		case minyan.StreamTextDelta:
			streamed.WriteString(e.Delta)
		default:
			streamed.WriteString("[" + e.Type + "]")
		}
	})
	return msg, streamed.String(), *requests
}

type cityArgs struct {
	City string `json:"city"`
}

func sse(deltas ...string) (int, string, string) {
	var b strings.Builder
	for _, d := range deltas {
		text, _ := json.Marshal(d)
		b.WriteString(`data: {"choices":[{"index":0,"delta":{"content":` + string(text) + `}}]}` + "\n\n")
	}
	b.WriteString(`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n")
	return 200, "text/event-stream", b.String()
}

func TestLocalWithoutTools(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "12345678-note.txt"), []byte("the secret is 42"), 0o600); err != nil {
		t.Fatal(err)
	}
	noticed := 0
	serve := func(_ int, body map[string]any) (int, string, string) {
		if body["tools"] != nil {
			return 400, "application/json", `{"error":{"message":"registry.ollama.ai/library/small does not support tools"}}`
		}
		return sse("ok")
	}
	msg, streamed, requests := local(t, Local{Folder: folder, OnNoTools: func() { noticed++ }}, serve)
	if msg.Text() != "ok" || streamed != "[start]ok[done]" || noticed != 1 || len(requests) != 2 {
		t.Fatalf("%+v, streamed %q, noticed %d, %d requests", msg, streamed, noticed, len(requests))
	}
	// Text only, and nobody speaks twice in a row.
	sent, _ := json.Marshal(requests[1]["messages"])
	if n := len(requests[1]["messages"].([]any)); n != 1 || !strings.Contains(string(sent), "the secret is 42") || !strings.Contains(string(sent), "rain") {
		t.Fatalf("sent: %s", sent)
	}
	if _, _, requests = local(t, Local{Folder: folder, NoTools: true}, serve); len(requests) != 1 {
		t.Fatalf("%d requests", len(requests))
	}
	// Another error is not tried again.
	msg, _, requests = local(t, Local{}, func(int, map[string]any) (int, string, string) {
		return 400, "application/json", `{"error":{"message":"bad temperature"}}`
	})
	if msg.StopReason != minyan.StopError || len(requests) != 1 {
		t.Fatalf("%+v, %d requests", msg, len(requests))
	}
}

func TestLocalWrittenCalls(t *testing.T) {
	for text, want := range map[string]string{
		`{"name": "get_weather", "arguments": {"city": "Oslo"}}`:                          `{"city": "Oslo"}`,
		`<tool_call>{"name":"get_weather","arguments":{"city":"Oslo"}}</tool_call>`:       `{"city":"Oslo"}`,
		"```json\n{\"name\":\"get_weather\",\"parameters\":{\"city\":\"Oslo\"}}\n```":     `{"city":"Oslo"}`,
		`[TOOL_CALLS][{"name":"get_weather","arguments":"{\"city\":\"Oslo\"}"}]`:          `{"city":"Oslo"}`,
		"<think>hm</think>\n{\"name\":\"get_weather\",\"arguments\":{\"city\":\"Oslo\"}}": `{"city":"Oslo"}`,
		`You could call {"name":"get_weather","arguments":{"city":"Oslo"}}`:               "",
		`{"name":"format_disk","arguments":{}}`:                                           "",
		`{"name":"get_weather","arguments":"Oslo"}`:                                       "",
	} {
		msg, _, _ := local(t, Local{}, func(int, map[string]any) (int, string, string) { return sse(text) })
		got := ""
		if calls := msg.ToolCalls(); len(calls) == 1 && msg.StopReason == minyan.StopToolUse && msg.Text() == "" {
			got = string(calls[0].Arguments)
		}
		if got != want {
			t.Errorf("%s: call %q, want %q (%+v)", text, got, want, msg)
		}
	}
}

func TestLocalThinkTags(t *testing.T) {
	msg, streamed, _ := local(t, Local{}, func(int, map[string]any) (int, string, string) {
		return sse("\n<th", "ink>a ", "< b</t", "hink>\n\n", "Hello", " <think>")
	})
	if streamed != "[start](a )(< b)Hello <think>[done]" || msg.Text() != "Hello <think>" || msg.Content[0].Text != "a < b" {
		t.Fatalf("streamed %q, reply %+v", streamed, msg.Content)
	}
	// The template wrote the opening tag.
	msg, _, _ = local(t, Local{}, func(int, map[string]any) (int, string, string) { return sse("a</think>Hello") })
	if msg.Text() != "Hello" || msg.Content[0].Type != provider.PartReasoning {
		t.Fatalf("reply %+v", msg.Content)
	}
}

func TestLocalServers(t *testing.T) {
	// One that can't stream.
	msg, streamed, _ := local(t, Local{}, func(int, map[string]any) (int, string, string) {
		return 200, "application/json", `{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[
			{"id":"a","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Oslo\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":7,"completion_tokens":2}}`
	})
	if calls := msg.ToolCalls(); len(calls) != 1 || string(calls[0].Arguments) != `{"city":"Oslo"}` || msg.Usage.InputTokens != 7 {
		t.Fatalf("%+v, streamed %q", msg, streamed)
	}
	// One that says nothing.
	msg, _, _ = local(t, Local{}, func(int, map[string]any) (int, string, string) { return sse() })
	if msg.StopReason != minyan.StopError || msg.ErrorMessage != errEmptyReply.Error() {
		t.Fatalf("%+v", msg)
	}
	// One that is off.
	srv := httptest.NewServer(nil)
	srv.Close()
	msg, _, _ = ask(Local{}, compat.Chat("small", compat.WithBaseURL(srv.URL+"/v1")), new([]map[string]any))
	if !strings.Contains(msg.ErrorMessage, "nothing answers at "+srv.URL) {
		t.Fatalf("%+v", msg)
	}
}
