package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zendev-sh/goai/provider"

	"github.com/tzookb/minyan"
)

// The test binary doubles as a stdio server.
func TestMain(m *testing.M) {
	switch os.Getenv("MCP_TEST_SERVER") {
	case "run":
		if err := testServer().Run(context.Background(), &sdk.StdioTransport{}); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "crash":
		fmt.Fprintln(os.Stderr, "missing GITHUB_TOKEN")
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func testServer() *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1"},
		&sdk.ServerOptions{Instructions: "Be gentle.", PageSize: 2})
	add := func(name, schema string, run func(json.RawMessage) *sdk.CallToolResult) {
		s.AddTool(&sdk.Tool{Name: name, Title: "Title " + name, Description: "Does " + name, InputSchema: json.RawMessage(schema)},
			func(_ context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				return run(r.Params.Arguments), nil
			})
	}
	text := func(s string) *sdk.CallToolResult {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: s}}}
	}
	add("echo", `{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}`,
		func(a json.RawMessage) *sdk.CallToolResult { return text(string(a)) })
	add("fail", `{"type":"object"}`, func(json.RawMessage) *sdk.CallToolResult {
		r := text("no such issue")
		r.IsError = true
		return r
	})
	add("env.get", `{"type":"object"}`, func(json.RawMessage) *sdk.CallToolResult {
		return text(os.Getenv("SECRET") + "|" + os.Getenv("GIVEN"))
	})
	add("long", `{"type":"object"}`, func(json.RawMessage) *sdk.CallToolResult { return text(strings.Repeat("é", 100)) })
	add("mixed", `{"type":"object"}`, func(json.RawMessage) *sdk.CallToolResult {
		return &sdk.CallToolResult{Content: []sdk.Content{
			&sdk.TextContent{Text: "chart"},
			&sdk.ImageContent{MIMEType: "image/png", Data: []byte("png")},
			&sdk.EmbeddedResource{Resource: &sdk.ResourceContents{URI: "file:///a", Text: "body"}},
		}}
	})
	add("structured", `{"type":"object"}`, func(json.RawMessage) *sdk.CallToolResult {
		return &sdk.CallToolResult{StructuredContent: map[string]any{"ok": true}}
	})
	return s
}

func connect(t *testing.T, s Server) *Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel() // the connection has to survive this
	c, err := Connect(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func inMemory(t *testing.T, s Server) *Conn {
	t.Helper()
	serverSide, clientSide := sdk.NewInMemoryTransports()
	if _, err := testServer().Connect(context.Background(), serverSide, nil); err != nil {
		t.Fatal(err)
	}
	s.Transport = clientSide
	return connect(t, s)
}

func tools(t *testing.T, c *Conn) []minyan.Tool {
	t.Helper()
	ts, err := c.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func call(t *testing.T, c *Conn, ctx context.Context, name, args string) minyan.ToolResult {
	t.Helper()
	for _, tool := range tools(t, c) {
		if tool.Name == name {
			r, err := tool.Execute(ctx, "id", json.RawMessage(args), nil)
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
	}
	t.Fatalf("no tool %s", name)
	return minyan.ToolResult{}
}

func TestTools(t *testing.T) {
	c := inMemory(t, Server{Name: "my srv", Deferred: true})
	ts := tools(t, c)
	var names []string
	for _, tool := range ts {
		names = append(names, tool.Name)
		if !tool.Deferred {
			t.Errorf("%s is not deferred", tool.Name)
		}
	}
	// All pages, sorted, with characters that vendors reject replaced.
	want := []string{"my_srv__echo", "my_srv__env_get", "my_srv__fail", "my_srv__long", "my_srv__mixed", "my_srv__structured"}
	if !slices.Equal(names, want) {
		t.Errorf("names = %v", names)
	}
	if ts[0].Label != "Title echo" || ts[0].Description != "Does echo" {
		t.Errorf("echo = %+v", ts[0])
	}
	if got := string(ts[2].Parameters); got != `{"properties":{},"type":"object"}` {
		t.Errorf("schema without arguments = %s", got)
	}
	if c.Instructions() != "Be gentle." {
		t.Errorf("instructions = %q", c.Instructions())
	}
}

func TestResults(t *testing.T) {
	ctx := context.Background()
	c := inMemory(t, Server{MaxResultBytes: 51})

	// Large integers must arrive as they were written.
	if r := call(t, c, ctx, "echo", `{"n":9007199254740993}`); r.Content[0].Text != `{"n":9007199254740993}` {
		t.Errorf("echo = %q", r.Content[0].Text)
	}
	if r := call(t, c, ctx, "fail", `{}`); !r.IsError || r.Content[0].Text != "no such issue" {
		t.Errorf("fail = %+v", r)
	}
	if r := call(t, c, ctx, "structured", `{}`); r.Content[0].Text != `{"ok":true}` {
		t.Errorf("structured = %+v", r)
	}
	r := call(t, c, ctx, "long", `{}`)
	if !strings.HasPrefix(r.Content[0].Text, strings.Repeat("é", 25)+"\n\n[Cut: this is the first 50 of 200 bytes") || !r.Details.(ResultDetails).Truncated {
		t.Errorf("long = %+v", r)
	}

	c = inMemory(t, Server{})
	r = call(t, c, ctx, "mixed", `{}`)
	if want := "chart\n[image, image/png, 3 bytes: you cannot see it]\n[resource file:///a]\nbody"; r.Content[0].Text != want {
		t.Errorf("mixed = %q", r.Content[0].Text)
	}
	if len(r.Content) != 2 || r.Content[1].Type != provider.PartImage {
		t.Errorf("the image is not kept: %+v", r.Content)
	}
}

func TestCommand(t *testing.T) {
	t.Setenv("SECRET", "leaked")
	c := connect(t, Server{Command: []string{os.Args[0]}, Env: map[string]string{"MCP_TEST_SERVER": "run", "GIVEN": "yes"}})
	if r := call(t, c, context.Background(), "env_get", `{}`); r.Content[0].Text != "|yes" {
		t.Errorf("server environment = %q", r.Content[0].Text)
	}
	if err := c.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}

func TestConnectErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Connect(ctx, Server{Name: "gh", Command: []string{os.Args[0]}, Env: map[string]string{"MCP_TEST_SERVER": "crash"}})
	if err == nil || !strings.Contains(err.Error(), "mcp gh:") || !strings.Contains(err.Error(), "missing GITHUB_TOKEN") {
		t.Errorf("crash: %v", err)
	}
	for _, s := range []Server{{}, {URL: "http://x", Command: []string{"y"}}} {
		if _, err := Connect(ctx, s); err == nil || !strings.Contains(err.Error(), "exactly one") {
			t.Errorf("%+v: %v", s, err)
		}
	}
}

type userKey struct{}

type userAuth struct{}

func (userAuth) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if u, ok := r.Context().Value(userKey{}).(string); ok {
		r.Header.Set("X-User", u)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func TestHTTP(t *testing.T) {
	s := testServer()
	s.AddTool(&sdk.Tool{Name: "whoami", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(_ context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			h := r.Extra.Header
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: h.Get("X-App") + "/" + h.Get("X-User")}}}, nil
		})
	srv := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, nil))
	t.Cleanup(srv.Close)

	c := connect(t, Server{URL: srv.URL, Headers: map[string]string{"X-App": "app"}, HTTPClient: &http.Client{Transport: userAuth{}}})
	for _, user := range []string{"ana", "ben"} {
		ctx := context.WithValue(context.Background(), userKey{}, user)
		if r := call(t, c, ctx, "whoami", `{}`); r.Content[0].Text != "app/"+user {
			t.Errorf("whoami = %q", r.Content[0].Text)
		}
	}
}

// A deferred MCP tool goes through the real loop: search, call_tool, result. The tool list must
// be the same in every request, or the prompt cache is lost.
func TestDeferredInLoop(t *testing.T) {
	c := inMemory(t, Server{Name: "srv", Deferred: true})
	var lists []string
	step := func(name, args string) minyan.Message {
		return minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopToolUse, Content: []provider.Part{
			{Type: provider.PartToolCall, ToolCallID: fmt.Sprint(len(lists)), ToolName: name, ToolInput: json.RawMessage(args)}}}
	}
	stream := func(_ context.Context, _ provider.LanguageModel, req minyan.StreamRequest, _ func(minyan.StreamEvent)) minyan.Message {
		b := ""
		for _, tool := range req.Tools {
			b += tool.Name + tool.Description + string(tool.Parameters) + "\n"
		}
		lists = append(lists, b)
		switch len(lists) {
		case 1:
			return step(minyan.ToolSearchName, `{"query":"echo"}`)
		case 2:
			return step(minyan.CallToolName, `{"name":"srv__echo","arguments":{"n":7}}`)
		}
		return minyan.Assistant("done")
	}
	cx := minyan.Context{Tools: tools(t, c)}
	msgs := minyan.RunLoop(context.Background(), []minyan.Message{minyan.User("go")}, &cx, minyan.LoopConfig{Stream: stream}, func(minyan.Event) {})

	var last minyan.Message
	for _, m := range msgs {
		if m.Role == minyan.RoleToolResult {
			last = m
		}
	}
	if last.ToolName != "srv__echo" || last.Text() != `{"n":7}` {
		t.Errorf("result = %+v", last)
	}
	if len(lists) != 3 || lists[0] != lists[1] || lists[1] != lists[2] {
		t.Errorf("the tool list changed between requests: %q", lists)
	}
}
