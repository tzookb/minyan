package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/openai"
)

func stubTool(name, desc string, deferred bool) Tool {
	return Tool{Name: name, Description: desc, Deferred: deferred,
		Parameters: json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}`),
		Execute: func(context.Context, string, json.RawMessage, func(ToolResult)) (ToolResult, error) {
			return TextResult(name+" ran", nil), nil
		}}
}

func deferredSet() []Tool {
	return []Tool{
		stubTool("get_weather", "Current weather for a city", true),
		stubTool("read", "Read a file", false),
		stubTool("create_invoice", "Bill a customer", true),
	}
}

func toolNames(tools []Tool) string {
	var out []string
	for _, t := range tools {
		out = append(out, t.Name)
	}
	return strings.Join(out, " ")
}

// The default: the tool list never changes, the search result carries the definitions, and
// call_tool runs as the tool it names.
func TestDeferredLoadInResult(t *testing.T) {
	s := &scripted{replies: []Message{
		{StopReason: StopToolUse, Content: Parts{toolCall("1", ToolSearchName, `{"query":"weather"}`)}},
		{StopReason: StopToolUse, Content: Parts{toolCall("2", CallToolName, `{"name":"get_weather","arguments":{"city":"SF"}}`)}},
		{StopReason: StopToolUse, Content: Parts{
			toolCall("3", CallToolName, `{"name":"create_invoice","arguments":"{\"city\":\"SF\"}"}`), // arguments as a string
			toolCall("4", CallToolName, `{"name":"get_weather","arguments":{}}`),
			toolCall("5", CallToolName, `{"name":"nope","arguments":{}}`),
		}},
		{StopReason: StopStop, Content: Parts{textPart("done")}},
	}}
	var hooked, events []string
	cfg := LoopConfig{Stream: s.fn, BeforeToolCall: []BeforeToolCallHook{func(_ context.Context, c ToolCallContext) *BeforeToolCallResult {
		hooked = append(hooked, c.ToolCall.Name+string(c.Args))
		return nil
	}}}
	out := RunLoop(context.Background(), []Message{UserText("hi")}, &Context{Tools: deferredSet()}, cfg, func(e Event) {
		if e.Type == EventToolExecutionStart {
			events = append(events, e.ToolName)
		}
	})

	for i, r := range s.requests {
		if got := toolNames(r.Tools); got != "read tool_search call_tool" {
			t.Errorf("request %d tools = %q", i, got)
		}
		if r.Tools[1].Description != s.requests[0].Tools[1].Description {
			t.Errorf("request %d: search tool description changed", i)
		}
	}
	search := out[2].Text()
	if !strings.Contains(search, `{"name":"get_weather","description":"Current weather for a city","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}`) || strings.Contains(search, "create_invoice") {
		t.Errorf("search result: %s", search)
	}
	if out[4].ToolName != "get_weather" || out[4].ToolCallID != "2" || out[4].Text() != "get_weather ran" {
		t.Errorf("call_tool did not run the tool: %+v", out[4])
	}
	if out[6].Text() != "create_invoice ran" {
		t.Errorf("string arguments: %+v", out[6])
	}
	if !out[7].IsError || !strings.Contains(out[7].Text(), "Parameters schema") {
		t.Errorf("bad arguments should come back with the schema: %+v", out[7])
	}
	if !out[8].IsError || out[8].ToolName != CallToolName || !strings.Contains(out[8].Text(), `unknown tool "nope"`) {
		t.Errorf("unknown tool: %+v", out[8])
	}
	if got := strings.Join(hooked, " "); got != `tool_search{"query":"weather"} get_weather{"city":"SF"} create_invoice{"city":"SF"} call_tool{"name":"nope","arguments":{}}` {
		t.Errorf("hooks saw %s", got)
	}
	if got := strings.Join(events, " "); got != "tool_search get_weather create_invoice get_weather call_tool" {
		t.Errorf("events: %s", got)
	}
	// The vendor gets the result under the name the model called.
	sent := s.requests[2].Messages
	if p := sent[len(sent)-1].Content[0]; p.ToolName != CallToolName || p.ToolCallID != "2" {
		t.Errorf("result sent as %q", p.ToolName)
	}
}

func TestCallToolNameIsReserved(t *testing.T) {
	own := stubTool(CallToolName, "mine", false)
	tools := append(deferredSet(), own)
	if _, _, _, err := planTools(tools, nil, LoopConfig{}); err == nil {
		t.Error("want an error with LoadInResult")
	}
	got, _, _, err := planTools(tools, nil, LoopConfig{DeferredLoading: LoadInToolList})
	if err != nil || toolNames(got) != "read call_tool tool_search" {
		t.Errorf("tool-list mode: %q %v", toolNames(got), err)
	}
	if tc := (ToolCall{Name: CallToolName, Arguments: json.RawMessage(`{"name":"read","arguments":{}}`)}); unwrapCall(tc, tools).Name != CallToolName {
		t.Error("the app's own call_tool must not be unwrapped")
	}
}

func TestDeferredLoadInToolList(t *testing.T) {
	s := &scripted{replies: []Message{
		{StopReason: StopToolUse, Content: Parts{toolCall("1", ToolSearchName, `{"query":"weather"}`)}},
		{StopReason: StopToolUse, Content: Parts{toolCall("2", "get_weather", `{"city":"SF"}`)}},
		{StopReason: StopToolUse, Content: Parts{toolCall("3", ToolSearchName, `{"query":"invoice"}`)}},
		{StopReason: StopStop, Content: Parts{textPart("done")}},
	}}
	var hooked []string
	cfg := LoopConfig{Stream: s.fn, DeferredLoading: LoadInToolList, BeforeToolCall: []BeforeToolCallHook{func(_ context.Context, c ToolCallContext) *BeforeToolCallResult {
		hooked = append(hooked, c.ToolCall.Name)
		return nil
	}}}
	out := RunLoop(context.Background(), []Message{UserText("hi")}, &Context{Tools: deferredSet()}, cfg, nil)

	want := []string{
		"read tool_search",
		"read tool_search get_weather",
		"read tool_search get_weather",
		"read tool_search get_weather create_invoice",
	}
	for i, r := range s.requests {
		if got := toolNames(r.Tools); got != want[i] {
			t.Errorf("request %d tools = %q, want %q", i, got, want[i])
		}
		if r.ToolSearch != nil || len(deferredTools(r.Tools)) != 0 {
			t.Errorf("request %d must not carry native search or deferred flags", i)
		}
	}
	if !strings.Contains(s.requests[0].Tools[1].Description, "create_invoice") {
		t.Errorf("search tool does not list deferred names: %q", s.requests[0].Tools[1].Description)
	}
	if s.requests[0].Tools[1].Description != s.requests[3].Tools[1].Description {
		t.Error("search tool description must stay the same as tools load")
	}
	if out[4].Text() != "get_weather ran" {
		t.Errorf("loaded tool did not run: %+v", out[4])
	}
	if got := strings.Join(hooked, " "); got != "tool_search get_weather tool_search" {
		t.Errorf("hooks saw %q", got)
	}

	// A transcript saved as JSON resumes with the same tools; dropping messages unloads them.
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var saved []Message
	if err := json.Unmarshal(b, &saved); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		msgs []Message
		want string
	}{{saved, want[3]}, {saved[5:], "read tool_search create_invoice"}, {nil, want[0]}} {
		tools, _, _, err := planTools(deferredSet(), tt.msgs, LoopConfig{DeferredLoading: LoadInToolList})
		if err != nil || toolNames(tools) != tt.want {
			t.Errorf("resumed with %q (%v), want %q", toolNames(tools), err, tt.want)
		}
	}
}

// A model that calls a deferred tool without searching gets its definition for the retry.
func TestDeferredDirectCallLoadsTool(t *testing.T) {
	s := &scripted{replies: []Message{
		{StopReason: StopToolUse, Content: Parts{toolCall("1", "get_weather", `{}`)}},
		{StopReason: StopStop, Content: Parts{textPart("done")}},
	}}
	out := RunLoop(context.Background(), []Message{UserText("hi")}, &Context{Tools: deferredSet()}, LoopConfig{Stream: s.fn, DeferredLoading: LoadInToolList}, nil)
	if !out[2].IsError || !strings.Contains(out[2].Text(), "Validation failed") {
		t.Errorf("want validation error, got %+v", out[2])
	}
	if got := toolNames(s.requests[1].Tools); got != "read tool_search get_weather" {
		t.Errorf("tools = %q", got)
	}
}

func TestSearchToolsOverride(t *testing.T) {
	run := func(search SearchToolsFunc) (Message, string) {
		s := &scripted{replies: []Message{
			{StopReason: StopToolUse, Content: Parts{toolCall("1", ToolSearchName, `{"query":"q"}`)}},
			{StopReason: StopStop, Content: Parts{textPart("done")}},
		}}
		out := RunLoop(context.Background(), []Message{UserText("hi")}, &Context{Tools: deferredSet()}, LoopConfig{Stream: s.fn, SearchTools: search, DeferredLoading: LoadInToolList}, nil)
		return out[2], toolNames(s.requests[1].Tools)
	}
	res, tools := run(func(_ context.Context, q string, d []Tool) ([]string, error) {
		if q != "q" || len(d) != 2 {
			t.Errorf("got query %q and %d tools", q, len(d))
		}
		return []string{"create_invoice", "nope", "read", "create_invoice"}, nil
	})
	if tools != "read tool_search create_invoice" || strings.Count(res.Text(), "create_invoice") != 1 {
		t.Errorf("tools %q, result %q", tools, res.Text())
	}
	res, tools = run(func(context.Context, string, []Tool) ([]string, error) { return nil, errors.New("index down") })
	if !res.IsError || !strings.Contains(res.Text(), "index down") || tools != "read tool_search" {
		t.Errorf("tools %q, result %+v", tools, res)
	}
}

func TestToolSearchNameIsReserved(t *testing.T) {
	own := stubTool(ToolSearchName, "mine", false)
	s := &scripted{replies: []Message{{StopReason: StopStop, Content: Parts{textPart("ok")}}, {StopReason: StopStop}}}
	out := RunLoop(context.Background(), []Message{UserText("hi")}, &Context{Tools: append(deferredSet(), own)}, LoopConfig{Stream: s.fn}, nil)
	if last := out[len(out)-1]; last.StopReason != StopError || len(s.requests) != 0 {
		t.Errorf("want an error before any request, got %+v", last)
	}
	// Without deferred tools the name is free and nothing is added.
	RunLoop(context.Background(), []Message{UserText("hi")}, &Context{Tools: []Tool{own}}, LoopConfig{Stream: s.fn}, nil)
	if got := toolNames(s.requests[0].Tools); got != ToolSearchName {
		t.Errorf("tools = %q", got)
	}
}

func TestRankTools(t *testing.T) {
	tools := []Tool{
		{Name: "github_create_issue", Description: "Open an issue in a repository"},
		{Name: "github_list_pulls", Description: "List pull requests in a repository"},
		{Name: "slackSendMessage", Description: "Post to a channel"},
		{Name: "calendar_add", Description: "Schedule a meeting", Parameters: json.RawMessage(`{"properties":{"who":{"type":"array","items":{"properties":{"email":{"description":"attendee address"}}}}}}`)},
	}
	for query, want := range map[string]string{
		"create github issues":            "github_create_issue",
		"send a message":                  "slackSendMessage",
		"attendee":                        "calendar_add",
		"calendar_add, github_list_pulls": "github_list_pulls calendar_add",
		"zzz":                             "",
		"":                                "",
	} {
		got, err := rankTools(context.Background(), query, tools)
		if n := len(strings.Fields(want)); len(got) > n && n > 0 {
			got = got[:n]
		}
		if err != nil || strings.Join(got, " ") != want {
			t.Errorf("%q: got %v (%v), want %q", query, got, err, want)
		}
	}
	var many []Tool
	for i := range 2000 {
		many = append(many, Tool{Name: fmt.Sprintf("tool_number_%d", i)})
	}
	if got, _ := rankTools(context.Background(), "tool", many); len(got) != maxSearchResults {
		t.Errorf("got %d results, want %d", len(got), maxSearchResults)
	}
	if d := searchDescription(many, false); len(d) > maxNameListBytes+50 || !strings.Contains(d, "more)") {
		t.Errorf("name list is not capped: %d bytes", len(d))
	}
}

// sseServer replies with one event list per request and records request bodies.
func sseServer(t *testing.T, replies ...[]string) (string, *[]map[string]any) {
	t.Helper()
	bodies := &[]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		*bodies = append(*bodies, body)
		if len(*bodies) > len(replies) {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range replies[len(*bodies)-1] {
			var head struct{ Type string }
			_ = json.Unmarshal([]byte(e), &head)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", head.Type, e)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, bodies
}

// claudeReply streams complete content blocks as one Anthropic response.
func claudeReply(stop string, blocks ...string) []string {
	out := []string{`{"type":"message_start","message":{"id":"m","role":"assistant","model":"claude","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`}
	for i, b := range blocks {
		var block map[string]any
		_ = json.Unmarshal([]byte(b), &block)
		var delta string
		if in, ok := block["input"]; ok {
			raw, _ := json.Marshal(in)
			partial, _ := json.Marshal(string(raw))
			delta = fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"input_json_delta","partial_json":%s}}`, i, partial)
			block["input"] = map[string]any{}
		}
		start, _ := json.Marshal(block)
		out = append(out, fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":%s}`, i, start))
		if delta != "" {
			out = append(out, delta)
		}
		out = append(out, fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, i))
	}
	return append(out, `{"type":"message_delta","delta":{"stop_reason":"`+stop+`"},"usage":{"output_tokens":5}}`, `{"type":"message_stop"}`)
}

// blockTypes flattens the content block types of an Anthropic request.
func blockTypes(body map[string]any) string {
	var out []string
	for _, m := range body["messages"].([]any) {
		for _, b := range m.(map[string]any)["content"].([]any) {
			out = append(out, b.(map[string]any)["type"].(string))
		}
	}
	return strings.Join(out, " ")
}

const (
	searchUse    = `{"type":"server_tool_use","id":"srvtoolu_1","name":"tool_search_tool_bm25","input":{"query":"weather"}}`
	searchResult = `{"type":"tool_search_tool_result","tool_use_id":"srvtoolu_1","content":{"type":"tool_search_tool_search_result","tool_references":[{"type":"tool_reference","tool_name":"get_weather"}]}}`
	weatherUse   = `{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{"city":"SF"}}`
	doneText     = `{"type":"text","text":"done"}`
)

func claudeSearch(provider.LanguageModel) *provider.ToolDefinition {
	d := anthropic.Tools.ToolSearchToolBM25()
	return &d
}

func TestNativeToolSearchClaude(t *testing.T) {
	url, bodies := sseServer(t, claudeReply("tool_use", searchUse, searchResult, weatherUse), claudeReply("end_turn", doneText))
	a := New(Options{
		Model: anthropic.Chat("claude-opus-5-6", anthropic.WithAPIKey("x"), anthropic.WithBaseURL(url)),
		Tools: deferredSet(),
		Loop:  LoopConfig{NativeToolSearch: claudeSearch},
	})
	if err := a.Prompt(context.Background(), UserText("weather?")); err != nil || a.LastError() != "" {
		t.Fatal(err, a.LastError())
	}
	for i, body := range *bodies {
		var got []string
		for _, raw := range body["tools"].([]any) {
			d := raw.(map[string]any)
			got = append(got, fmt.Sprintf("%v:%v", d["name"], d["defer_loading"] == true))
		}
		if want := "tool_search_tool_bm25:false get_weather:true read:false create_invoice:true"; strings.Join(got, " ") != want {
			t.Errorf("request %d tools = %v, want %s", i, got, want)
		}
	}
	if got := blockTypes((*bodies)[1]); got != "text server_tool_use tool_search_tool_result tool_use tool_result" {
		t.Errorf("replayed blocks: %s", got)
	}
	msgs := a.Messages()
	if len(msgs) != 4 || msgs[2].ToolName != "get_weather" || msgs[2].IsError {
		t.Fatalf("want exactly one tool result, for get_weather: %+v", msgs)
	}

	// Another vendor takes over: the search blocks go, the tool stays loaded.
	tools, search, sent, err := planTools(deferredSet(), msgs, LoopConfig{DeferredLoading: LoadInToolList})
	if err != nil || search != nil || toolNames(tools) != "read tool_search get_weather" {
		t.Errorf("after switching: tools %q search %v err %v", toolNames(tools), search, err)
	}
	if len(sent[1].Content) != 1 || sent[1].Content[0].ToolName != "get_weather" {
		t.Errorf("search blocks were not removed: %+v", sent[1].Content)
	}
	if len(msgs[1].Content) != 2 {
		t.Error("the transcript itself must not change")
	}

	// A removed tool may not be referenced any more, or Claude rejects the request.
	_, _, sent, _ = planTools(deferredSet()[1:], msgs, LoopConfig{NativeToolSearch: claudeSearch})
	if got := referencedTools(sent[1].Content[0]); len(got) != 0 {
		t.Errorf("still references %v", got)
	}
	if got := referencedTools(msgs[1].Content[0]); !slices.Equal(got, []string{"get_weather"}) {
		t.Errorf("transcript references changed: %v", got)
	}
}

// Tools loaded by the fallback stay callable when a native-search model takes over.
func TestSwitchToNativeKeepsLoadedTools(t *testing.T) {
	msgs := []Message{{Role: RoleToolResult, ToolName: ToolSearchName, Details: ToolSearchDetails{Loaded: []string{"get_weather"}}}}
	tools, search, _, err := planTools(deferredSet(), msgs, LoopConfig{NativeToolSearch: claudeSearch})
	if err != nil || search == nil || len(tools) != 3 || toolNames(deferredTools(tools)) != "create_invoice" {
		t.Errorf("tools %+v search %v err %v", tools, search, err)
	}
}

func TestServerCallsAreNotExecuted(t *testing.T) {
	t.Run("claude web search", func(t *testing.T) {
		url, bodies := sseServer(t,
			claudeReply("tool_use",
				`{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"x"}}`,
				`{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[]}`,
				`{"type":"tool_use","id":"toolu_1","name":"read","input":{"city":"SF"}}`),
			claudeReply("end_turn", doneText))
		a := New(Options{Model: anthropic.Chat("claude-opus-5-6", anthropic.WithAPIKey("x"), anthropic.WithBaseURL(url)), Tools: deferredSet()[1:2]})
		if err := a.Prompt(context.Background(), UserText("hi")); err != nil || a.LastError() != "" {
			t.Fatal(err, a.LastError())
		}
		if got := blockTypes((*bodies)[1]); got != "text server_tool_use web_search_tool_result tool_use tool_result" {
			t.Errorf("replayed blocks: %s", got)
		}
	})
	t.Run("openai web search", func(t *testing.T) {
		item := `{"type":"web_search_call","id":"ws_1","status":"completed"}`
		url, bodies := sseServer(t, []string{
			`{"type":"response.output_item.added","output_index":0,"item":` + item + `}`,
			`{"type":"response.output_item.done","output_index":0,"item":` + item + `}`,
			`{"type":"response.output_text.delta","output_index":1,"delta":"done"}`,
			`{"type":"response.completed","response":{"id":"r","status":"completed","model":"gpt","output":[` + item + `,{"type":"message","id":"m","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":1,"output_tokens":1}}}`,
		})
		a := New(Options{Model: openai.Chat("gpt-6.3", openai.WithAPIKey("x"), openai.WithBaseURL(url))})
		if err := a.Prompt(context.Background(), UserText("hi")); err != nil || a.LastError() != "" {
			t.Fatal(err, a.LastError())
		}
		msgs := a.Messages()
		if len(*bodies) != 1 || len(msgs) != 2 || msgs[1].StopReason != StopStop {
			t.Errorf("want one request and a finished turn, got %d requests, %+v", len(*bodies), msgs)
		}
		if !slices.ContainsFunc(msgs[1].Content, isServerCall) {
			t.Error("the server call should stay in the transcript")
		}
	})
}
