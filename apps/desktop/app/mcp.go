package app

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/mcp"
)

// Server is an MCP server the user added: a Command to start, or a URL.
type Server struct {
	ID      string `json:"id"`
	Name    string `json:"name"` // goes in front of its tools' names
	Command string `json:"command,omitempty"`
	URL     string `json:"url,omitempty"`
	Off     bool   `json:"off,omitempty"`
}

// ServerState is a server as the settings screen shows it.
type ServerState struct {
	Server
	State string   `json:"state"` // off, connecting, ready, failed
	Error string   `json:"error,omitempty"`
	Tools []string `json:"tools"`
	// Secret tells whether environment variables or headers are saved. Their values are not sent.
	Secret bool `json:"secret"`
}

// servers keeps the connections to MCP servers.
type servers struct {
	ctx  context.Context
	runs sync.WaitGroup

	mu   sync.Mutex
	open map[string]*connection
}

type connection struct {
	cancel context.CancelFunc
	conn   *mcp.Conn
	state  string
	err    string
	tools  []minyan.Tool
}

func newServers(ctx context.Context) *servers {
	return &servers{ctx: ctx, open: map[string]*connection{}}
}

// connect connects to s in the background, instead of the connection it had. secret has a line per
// environment variable of the command (NAME=value) or header for the URL (Name: value).
func (m *servers) connect(s Server, secret string) {
	m.disconnect(s.ID)
	if s.Off {
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, time.Minute) // npx may have to download the server first
	c := &connection{cancel: cancel, state: "connecting"}
	m.mu.Lock()
	m.open[s.ID] = c
	m.mu.Unlock()
	m.runs.Go(func() {
		defer cancel()
		conn, tools, err := dial(ctx, s, secret)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.open[s.ID] != c { // replaced or removed meanwhile
			if conn != nil {
				m.runs.Go(func() { _ = conn.Close() })
			}
			return
		}
		if err != nil {
			c.state, c.err = "failed", err.Error()
			return
		}
		c.state, c.conn, c.tools = "ready", conn, tools
	})
}

func dial(ctx context.Context, s Server, secret string) (*mcp.Conn, []minyan.Tool, error) {
	o := mcp.Server{Name: s.Name, URL: s.URL}
	if s.URL != "" {
		o.Headers = pairs(secret, ":")
	} else {
		o.Env = pairs(secret, "=")
		var err error
		if o.Command, err = splitCommand(s.Command); err != nil {
			return nil, nil, err
		}
		if home, err := os.UserHomeDir(); err == nil {
			o.Dir = home // an app started from the desktop has no useful folder of its own
		}
	}
	conn, err := mcp.Connect(ctx, o)
	if err != nil {
		return nil, nil, err
	}
	tools, err := conn.Tools(ctx)
	if err != nil {
		return nil, nil, errors.Join(err, conn.Close())
	}
	return conn, tools, nil
}

func (m *servers) disconnect(id string) {
	m.mu.Lock()
	c := m.open[id]
	delete(m.open, id)
	m.mu.Unlock()
	if c == nil {
		return
	}
	c.cancel()
	if c.conn != nil {
		m.runs.Go(func() { _ = c.conn.Close() }) // waits for the server to stop
	}
}

func (m *servers) close() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.open))
	for id := range m.open {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.disconnect(id)
	}
	m.runs.Wait()
}

func (m *servers) state(s Server) ServerState {
	out := ServerState{Server: s, State: "off", Tools: []string{}}
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.open[s.ID]; c != nil {
		out.State, out.Error = c.state, c.err
		for _, t := range c.tools {
			out.Tools = append(out.Tools, t.Name)
		}
	}
	return out
}

// tools returns the tools of all servers, always in the same order, so that prompt caches hold.
func (m *servers) tools() []minyan.Tool {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []minyan.Tool
	for _, c := range m.open {
		out = append(out, c.tools...)
	}
	slices.SortFunc(out, func(a, b minyan.Tool) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// pairs reads one name and value per line.
func pairs(lines, sep string) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(lines) {
		if name, value, ok := strings.Cut(line, sep); ok {
			out[strings.TrimSpace(name)] = strings.TrimSpace(value)
		}
	}
	return out
}

// splitCommand splits a command line at spaces, except in quotes. No shell is involved: only a ~ at the
// start of a word means the home folder.
func splitCommand(line string) ([]string, error) {
	var out []string
	var word strings.Builder
	quote, inWord := rune(0), false
	end := func() {
		if inWord {
			w := word.String()
			if home, err := os.UserHomeDir(); err == nil && (w == "~" || strings.HasPrefix(w, "~/")) {
				w = filepath.Join(home, w[1:])
			}
			out = append(out, w)
		}
		word.Reset()
		inWord = false
	}
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(r)
		case r == '"' || r == '\'':
			quote, inWord = r, true
		case r == ' ' || r == '\t' || r == '\n':
			end()
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, errors.New("the command has a quote that is not closed")
	}
	end()
	if len(out) == 0 {
		return nil, errors.New("the command is empty")
	}
	return out, nil
}
