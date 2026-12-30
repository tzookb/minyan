// Package mcp gives an agent the tools of MCP servers (Model Context Protocol). Nothing in the
// framework imports it; connect to the servers you want and add their tools to minyan.Options.Tools.
package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tzookb/minyan"
)

const (
	// DefaultMaxResultBytes is how much text of one tool result reaches the model.
	DefaultMaxResultBytes = 50 * 1024

	// maxToolName is the longest tool name every vendor accepts.
	maxToolName = 64
	// maxStderrTail is how much of a server's error output a failed Connect reports.
	maxStderrTail = 2 << 10
)

// Server says how to reach one MCP server. Set exactly one of Command, URL and Transport.
type Server struct {
	// Name goes in front of every tool name, as in github__create_issue, so tools of different
	// servers can't clash. Empty keeps the server's own names.
	Name string

	// Command starts a local server and talks to it over stdin and stdout.
	Command []string
	// Env is added to the environment of Command. The server does not inherit yours, which may
	// hold API keys: it only gets PATH, HOME and the like.
	Env map[string]string
	// Dir is the working directory of Command. Empty is the current one.
	Dir string
	// Stderr receives the error output of Command. Nil drops it, but a failed Connect still
	// reports the end of it.
	Stderr io.Writer

	// URL is the address of a remote server (streamable HTTP).
	URL string
	// Headers are sent with every request to URL, for example Authorization.
	Headers map[string]string
	// HTTPClient sends the requests to URL. Tool calls use the ctx passed to Agent.Prompt, so its
	// Transport can add credentials per user. Nil is http.DefaultClient.
	HTTPClient *http.Client

	// Transport connects in any other way the MCP SDK supports, such as OAuth or the older SSE.
	Transport sdk.Transport

	// Deferred keeps the tool definitions out of the model's context until a tool search finds
	// them, see minyan.Tool. Use it for servers with many tools.
	Deferred bool
	// MaxResultBytes cuts the text of longer tool results. 0 is DefaultMaxResultBytes, a negative
	// value means no limit.
	MaxResultBytes int
}

// ResultDetails is the Details of a tool result, for logs and UIs.
type ResultDetails struct {
	Server string `json:"server,omitempty"`
	// Tool is the name the server knows the tool by.
	Tool string `json:"tool"`
	// Structured is the server's structured result, if it sent one.
	Structured any `json:"structured,omitempty"`
	// Truncated reports that the model did not get the whole text.
	Truncated bool `json:"truncated,omitempty"`
}

// Conn is a connection to a server. It is safe for concurrent use, so agents can share one.
type Conn struct {
	server  Server
	session *sdk.ClientSession
}

// Connect connects to a server. ctx only limits connecting; the connection lasts until Close.
func Connect(ctx context.Context, s Server) (*Conn, error) {
	transport, stderr, err := s.transport()
	if err != nil {
		return nil, s.wrap(err)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "minyan", Version: "1"},
		&sdk.ClientOptions{Capabilities: &sdk.ClientCapabilities{}})
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		if tail := stderr.String(); tail != "" {
			err = fmt.Errorf("%w\n%s", err, tail)
		}
		return nil, s.wrap(err)
	}
	return &Conn{server: s, session: session}, nil
}

// Close ends the connection and stops a server started with Command.
func (c *Conn) Close() error { return c.session.Close() }

// Instructions is the server's own text on how to use it, often empty. It is never sent to the
// model unless you add it to the system prompt.
func (c *Conn) Instructions() string {
	if r := c.session.InitializeResult(); r != nil {
		return r.Instructions
	}
	return ""
}

// Tools asks the server for its tools. They are sorted by name, so the same tools always give the
// same request and the prompt cache holds. A server may change its tools later: call Tools again
// and pass the result to Agent.SetTools when you want that, at the cost of the cache.
func (c *Conn) Tools(ctx context.Context) ([]minyan.Tool, error) {
	var out []minyan.Tool
	original := map[string]string{}
	for t, err := range c.session.Tools(ctx, nil) {
		if err != nil {
			return nil, c.server.wrap(fmt.Errorf("list tools: %w", err))
		}
		tool, err := c.tool(t)
		if err != nil {
			return nil, c.server.wrap(fmt.Errorf("tool %s: %w", t.Name, err))
		}
		if other, dup := original[tool.Name]; dup {
			return nil, c.server.wrap(fmt.Errorf("tools %q and %q both become %q", other, t.Name, tool.Name))
		}
		original[tool.Name] = t.Name
		out = append(out, tool)
	}
	slices.SortFunc(out, func(a, b minyan.Tool) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

func (c *Conn) tool(t *sdk.Tool) (minyan.Tool, error) {
	name, err := toolName(c.server.Name, t.Name)
	if err != nil {
		return minyan.Tool{}, err
	}
	params, err := parameters(t.InputSchema)
	if err != nil {
		return minyan.Tool{}, err
	}
	label := t.Title
	if label == "" && t.Annotations != nil {
		label = t.Annotations.Title
	}
	remote := t.Name
	return minyan.Tool{
		Name:        name,
		Label:       label,
		Description: t.Description,
		Parameters:  params,
		Deferred:    c.server.Deferred,
		Execute: func(ctx context.Context, _ string, args json.RawMessage, _ func(minyan.ToolResult)) (minyan.ToolResult, error) {
			res, err := c.session.CallTool(ctx, &sdk.CallToolParams{Name: remote, Arguments: args})
			if err != nil {
				return minyan.ToolResult{}, c.server.wrap(err)
			}
			return c.result(remote, res), nil
		},
	}, nil
}

// result converts a server's answer. The model only gets text, so everything else is named in a
// text; images also stay in Content for UIs.
func (c *Conn) result(tool string, res *sdk.CallToolResult) minyan.ToolResult {
	var texts []string
	var images minyan.Parts
	for _, content := range res.Content {
		switch v := content.(type) {
		case *sdk.TextContent:
			texts = append(texts, v.Text)
		case *sdk.ImageContent:
			images = append(images, minyan.Image(v.MIMEType, v.Data))
			texts = append(texts, fmt.Sprintf("[image, %s, %d bytes: you cannot see it]", v.MIMEType, len(v.Data)))
		case *sdk.AudioContent:
			texts = append(texts, fmt.Sprintf("[audio, %s, %d bytes: you cannot hear it]", v.MIMEType, len(v.Data)))
		case *sdk.ResourceLink:
			texts = append(texts, strings.TrimSpace(fmt.Sprintf("[resource %s] %s %s", v.URI, cmp.Or(v.Title, v.Name), v.Description)))
		case *sdk.EmbeddedResource:
			switch r := v.Resource; {
			case r == nil:
			case r.Blob != nil:
				texts = append(texts, fmt.Sprintf("[resource %s, %s, %d bytes: you cannot read it]", r.URI, r.MIMEType, len(r.Blob)))
			default:
				texts = append(texts, fmt.Sprintf("[resource %s]\n%s", r.URI, r.Text))
			}
		}
	}
	if len(res.Content) == 0 && res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			texts = append(texts, string(b))
		}
	}
	text, truncated := truncate(strings.Join(texts, "\n"), c.server.MaxResultBytes)
	return minyan.ToolResult{
		Content: append(minyan.Parts{minyan.Text(text)}, images...),
		IsError: res.IsError,
		Details: ResultDetails{Server: c.server.Name, Tool: tool, Structured: res.StructuredContent, Truncated: truncated},
	}
}

func truncate(s string, limit int) (string, bool) {
	if limit == 0 {
		limit = DefaultMaxResultBytes
	}
	if limit < 0 || len(s) <= limit {
		return s, false
	}
	cut := strings.ToValidUTF8(s[:limit], "")
	return fmt.Sprintf("%s\n\n[Cut: this is the first %d of %d bytes. Ask for less, for example with a filter or a page.]", cut, len(cut), len(s)), true
}

// toolName joins the names and replaces characters vendors reject.
func toolName(server, tool string) (string, error) {
	name := tool
	if server != "" {
		name = server + "__" + tool
	}
	name = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, name)
	if len(name) > maxToolName {
		return "", fmt.Errorf("%q is longer than %d characters, use a shorter Server.Name", name, maxToolName)
	}
	return name, nil
}

// parameters is the schema as vendors want it: an object, with properties even when it has none.
// Marshaling sorts the keys, so the same schema always gives the same bytes.
func parameters(schema any) (json.RawMessage, error) {
	m := map[string]any{}
	if schema != nil {
		b, err := json.Marshal(schema)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("input schema is not an object: %w", err)
		}
	}
	if m == nil {
		m = map[string]any{}
	}
	m["type"] = "object"
	if m["properties"] == nil {
		m["properties"] = map[string]any{}
	}
	return json.Marshal(m)
}

func (s Server) wrap(err error) error {
	name := s.Name
	if name == "" {
		name = s.URL
	}
	if name == "" && len(s.Command) > 0 {
		name = s.Command[0]
	}
	return fmt.Errorf("mcp %s: %w", name, err)
}

// transport also returns the end of the server's error output, which is empty without a Command.
func (s Server) transport() (sdk.Transport, *tail, error) {
	stderr := &tail{}
	set := 0
	for _, ok := range []bool{len(s.Command) > 0, s.URL != "", s.Transport != nil} {
		if ok {
			set++
		}
	}
	switch {
	case set != 1:
		return nil, stderr, errors.New("set exactly one of Command, URL and Transport")
	case s.Transport != nil:
		return s.Transport, stderr, nil
	case s.URL != "":
		return &sdk.StreamableClientTransport{Endpoint: s.URL, HTTPClient: s.httpClient(), DisableStandaloneSSE: true}, stderr, nil
	}
	// Not CommandContext: the server has to outlive the ctx of Connect.
	cmd := exec.Command(s.Command[0], s.Command[1:]...)
	cmd.Dir = s.Dir
	cmd.Env = s.environ()
	cmd.Stderr = stderr
	if s.Stderr != nil {
		cmd.Stderr = io.MultiWriter(stderr, s.Stderr)
	}
	// A child of the server that keeps stderr open must not block Close.
	cmd.WaitDelay = time.Second
	return &sdk.CommandTransport{Command: cmd}, stderr, nil
}

// inherited lists the variables a server gets from this process.
var inherited = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "LANG", "LC_ALL", "TZ", "TMPDIR",
	// Windows
	"APPDATA", "LOCALAPPDATA", "USERPROFILE", "USERNAME", "HOMEDRIVE", "HOMEPATH", "PROGRAMFILES",
	"PROGRAMDATA", "SYSTEMROOT", "SYSTEMDRIVE", "COMSPEC", "PATHEXT", "TEMP", "TMP",
}

func (s Server) environ() []string {
	env := []string{}
	for _, k := range inherited {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	for k, v := range s.Env {
		env = append(env, k+"="+v)
	}
	return env
}

func (s Server) httpClient() *http.Client {
	if len(s.Headers) == 0 {
		return s.HTTPClient
	}
	c := http.Client{}
	if s.HTTPClient != nil {
		c = *s.HTTPClient
	}
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Transport = headerTransport{base, s.Headers}
	return &c
}

type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (t headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range t.headers {
		r.Header.Set(k, v)
	}
	return t.base.RoundTrip(r)
}

// tail keeps the end of what is written to it.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if n := len(t.b) - maxStderrTail; n > 0 {
		t.b = append([]byte(nil), t.b[n:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.b))
}
