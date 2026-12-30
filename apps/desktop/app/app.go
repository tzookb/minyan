// Package app is the desktop app without its window: settings, keys, models, tools and the SQLite file.
// It serves the page and the API, and leaves windows and everything else that differs per system to
// package main. So it can be tested anywhere.
package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/apps/chat"
)

// Connection is a vendor account or a local server the user added, with the models picked from it.
type Connection struct {
	ID     string   `json:"id"`
	Vendor string   `json:"vendor"`
	Name   string   `json:"name"`
	Values values   `json:"values"` // of the fields that are not secret
	Models []choice `json:"models"`
}

type choice struct {
	listed
	NoTools bool `json:"noTools,omitempty"` // found out by asking it
}

// settings is what is saved, apart from secrets.
type settings struct {
	Instructions string       `json:"instructions"` // added to the system prompt
	Reasoning    string       `json:"reasoning"`    // a minyan.ThinkingLevel; empty leaves it to the model
	Shell        bool         `json:"shell"`        // offer the tool that runs commands
	Default      string       `json:"default"`      // model of new chats
	Connections  []Connection `json:"connections"`
	Servers      []Server     `json:"servers"`
	Allowed      []string     `json:"allowed"` // tools that run without asking
}

// Options says where the app keeps its things.
type Options struct {
	Dir string // made when it isn't there
	// OpenURL opens a link in the user's browser.
	OpenURL func(url string) error
	Stream  minyan.StreamFn // for tests; nil calls the models
}

// App is the running app.
type App struct {
	http.Handler
	Chat *chat.Server

	opts    Options
	db      *DB
	keys    *Keys
	servers *servers
	cancel  context.CancelFunc

	mu  sync.Mutex
	set settings // replaced as a whole, never changed in place
}

// Open starts the app. Close it to save the replies in progress.
func Open(o Options) (*App, error) {
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	db, err := OpenDB(filepath.Join(o.Dir, "minyan.db"))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{opts: o, db: db, keys: OpenKeys(filepath.Join(o.Dir, "keys.json")), servers: newServers(ctx), cancel: cancel}
	if err := db.setting("app", &a.set); err != nil {
		cancel()
		return nil, errors.Join(err, db.Close())
	}
	a.Chat = chat.New(ctx, chat.Options{
		Store:     db,
		Uploads:   filepath.Join(o.Dir, "uploads"),
		Models:    a.models,
		Agent:     a.agent,
		Approvals: a,
		Page: chat.Page{
			Title:    "What can I help with?",
			Settings: true,
			Native:   true,
		},
	})
	a.Handler = a.routes()
	for _, s := range a.set.Servers {
		a.connect(s)
	}
	return a, nil
}

// Close stops the replies in progress and the MCP servers.
func (a *App) Close() error {
	a.cancel()
	a.Chat.Wait()
	a.servers.close()
	return a.db.Close()
}

func (a *App) settings() settings {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.set
}

// change saves what edit does to a copy of the settings.
func (a *App) change(edit func(*settings) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	next := a.set
	next.Connections, next.Servers, next.Allowed = slices.Clone(next.Connections), slices.Clone(next.Servers), slices.Clone(next.Allowed)
	if err := edit(&next); err != nil {
		return err
	}
	if err := a.db.saveSetting("app", next); err != nil {
		return err
	}
	a.set = next
	return nil
}

// models are the ones the user picked, the default first.
func (a *App) models() []chat.Model {
	set := a.settings()
	var out []chat.Model
	for _, c := range set.Connections {
		vd, ok := findVendor(c.Vendor)
		if !ok {
			continue
		}
		for _, m := range c.Models {
			out = append(out, chat.Model{
				ID: c.ID + "/" + m.ID, Name: m.Name, Group: c.Name, Window: window(c.Vendor, m.listed, c.Values),
				New: func() (minyan.Model, error) {
					v, err := a.values(c, vd)
					if err != nil {
						return nil, err
					}
					return vd.model(m.ID, v), nil
				},
			})
		}
	}
	if i := slices.IndexFunc(out, func(m chat.Model) bool { return m.ID == set.Default }); i > 0 {
		out = slices.Concat(out[i:i+1], out[:i], out[i+1:])
	}
	return out
}

func secretName(connection, field string) string { return "connection/" + connection + "/" + field }

// values are the fields of a connection with its secrets.
func (a *App) values(c Connection, vd vendor) (values, error) {
	out := values{}
	for _, f := range vd.Fields {
		v := strings.TrimSpace(c.Values[f.ID])
		if f.Secret {
			var err error
			if v, err = a.keys.Get(secretName(c.ID, f.ID)); err != nil {
				return nil, fmt.Errorf("can't read the keychain: %w", err)
			}
		}
		if v == "" && !f.Optional {
			return nil, fmt.Errorf("%s has no %s yet: add it in Settings", c.Name, f.Label)
		}
		out[f.ID] = v
	}
	return out, nil
}

// few is how many tools of MCP servers a model gets at once. With more it searches for them.
const few = 15

const shellTool = "bash"

func (a *App) agent(c chat.Chat) minyan.Options {
	set := a.settings()
	connID, modelID, _ := strings.Cut(c.Model.ID, "/")
	conn, _ := findConnection(set, connID)
	local := conn.Vendor == localKind

	tools := a.servers.tools()
	if len(tools) > few && !local { // searching is too much for most small models
		for i := range tools {
			tools[i].Deferred = true
		}
	}
	prompt := "You are a helpful assistant in a desktop chat app. Markdown is rendered. Today is " + time.Now().Format("Monday, 2 January 2006") + "."
	if set.Shell {
		tools = append(tools, chat.Bash(c.Folder))
		prompt += " The user's computer runs " + runtime.GOOS + "."
	}
	if len(tools) > 0 {
		prompt += " The user is asked before most tools run, and can say no."
	}
	if set.Instructions != "" {
		prompt += "\n\nThe user's instructions for every chat:\n" + set.Instructions
	}
	o := minyan.Options{SystemPrompt: prompt, Tools: tools}
	o.Loop.Stream = a.opts.Stream
	o.Loop.MaxTurns = 100
	o.Loop.ThinkingLevel = minyan.ThinkingLevel(set.Reasoning)
	// Only Claude needs markers for its cache.
	o.Loop.StreamOptions.PromptCaching = strings.Contains(strings.ToLower(modelID), "claude") && conn.Vendor != "openrouter"
	if local {
		o.Loop.MaxTurns = 25 // small models can go round in circles
		o.Loop.ThinkingLevel = ""
		i := slices.IndexFunc(conn.Models, func(m choice) bool { return m.ID == modelID })
		o.Loop.Stream = chat.Local{
			Folder: c.Folder, NoTools: i >= 0 && conn.Models[i].NoTools, Next: a.opts.Stream,
			OnNoTools: func() { a.noTools(connID, modelID) },
		}.Stream
	}
	return o
}

func (a *App) noTools(connID, modelID string) {
	_ = a.change(func(s *settings) error {
		for i, c := range s.Connections {
			if c.ID != connID {
				continue
			}
			s.Connections[i].Models = slices.Clone(c.Models)
			for j := range c.Models {
				if c.Models[j].ID == modelID {
					s.Connections[i].Models[j].NoTools = true
				}
			}
		}
		return nil
	})
}

// NeedsApproval asks about everything that reaches outside the chat, unless the user said not to.
// Commands are always asked about.
func (a *App) NeedsApproval(tool string) bool {
	switch tool {
	case "read", minyan.ToolSearchName: // attached files only, and no effect
		return false
	case shellTool:
		return true
	}
	return !slices.Contains(a.settings().Allowed, tool)
}

func (a *App) AlwaysAllow(tool string) error {
	if tool == shellTool {
		return nil
	}
	return a.change(func(s *settings) error {
		if !slices.Contains(s.Allowed, tool) {
			s.Allowed = append(s.Allowed, tool)
		}
		return nil
	})
}

func (a *App) connect(s Server) {
	secret, err := a.keys.Get("server/" + s.ID)
	if err != nil {
		secret = ""
	}
	a.servers.connect(s, secret)
}

func findConnection(s settings, id string) (Connection, bool) {
	i := slices.IndexFunc(s.Connections, func(c Connection) bool { return c.ID == id })
	if i < 0 {
		return Connection{}, false
	}
	return s.Connections[i], true
}

var notInNames = regexp.MustCompile(`[^a-zA-Z0-9]+`)

// newID returns name as an ID, with a number when it is taken.
func newID(name string, taken func(id string) bool) string {
	base := strings.ToLower(strings.Trim(notInNames.ReplaceAllString(name, "-"), "-"))
	base = cmp.Or(base, "server")
	for id, n := base, 2; ; n++ {
		if !taken(id) {
			return id
		}
		id = fmt.Sprintf("%s-%d", base, n)
	}
}
