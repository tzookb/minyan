// Command workspace is a workspace for a real estate agent whose screens are written by the model:
// ask for what you want to see, and it writes that view in OpenUI Lang, a small language for it.
//
//	ANTHROPIC_API_KEY=... go run .     # in apps/workspace, then open http://127.0.0.1:8080
//	go run . -demo                     # scripted replies, no key
//
// The model calls show_view with a program: which components, and a Query for their data. The page runs
// it with OpenUI and shadcn components (ui/src/library.tsx), and gets the data from this server. What is
// saved is the program and not the data, so a view opened next week shows next week's records. The
// page reports mistakes back, and they reach the model as the error of its tool call.
//
// The server knows the records and no components. A new component is a change in ui/ only.
//
// Each session is tagged with a customer or a deal, and its queries only reach the records with that tag.
//
// The records are made up. There is no login: add yours before you listen on anything but this machine.
package main

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider/anthropic"
)

//go:embed all:dist
var dist embed.FS

// view is a screen the model wrote.
type view struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Program string `json:"program"` // OpenUI Lang
	Version int    `json:"version"` // new each time the model writes it
}

// session is one conversation, with the views it has built.
type session struct {
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	Name        string   `json:"name"`
	Suggestions []string `json:"suggestions"`

	tag   string // the records it can reach; "" is all of them
	agent *minyan.Agent
	views []view // guarded by server.mu
}

type server struct {
	file      string // where everything is saved, or "" for in memory only
	checkTime time.Duration
	sessions  []*session

	mu       sync.Mutex // guards what follows, and the views of every session
	db       *database
	version  int
	checking map[int]chan []string // by view version: gets the problems the page found
}

// saved is the content of the file.
type saved struct {
	Records  map[string][]*row       `json:"records"`
	Sessions map[string]savedSession `json:"sessions"`
}

type savedSession struct {
	Messages []minyan.Message `json:"messages"`
	Views    []view           `json:"views"`
}

func newServer(stream minyan.StreamFn, file string) (*server, error) {
	s := &server{file: file, checkTime: 15 * time.Second, db: sampleData(time.Now), checking: map[int]chan []string{}, sessions: []*session{
		{ID: "business", Type: "Business", Name: "My business", Suggestions: []string{askBusiness, askBuyers, askBudget}},
		{ID: "palmetto", Type: "Deal", Name: "418 Palmetto Way", tag: "deal:palmetto", Suggestions: []string{askDue, askDeposit}},
		{ID: "halls", Type: "Customer", Name: "Marcus and Dee Hall", tag: "customer:halls", Suggestions: []string{askHomes}},
	}}
	var old saved
	if file != "" {
		b, err := os.ReadFile(file)
		if err == nil {
			err = json.Unmarshal(b, &old)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("reading %s: %w", file, err)
		}
	}
	for _, src := range s.db.sources {
		if rows, ok := old.Records[src.name]; ok {
			src.rows = rows
		}
	}
	for _, ses := range s.sessions {
		was := old.Sessions[ses.ID]
		ses.views = was.Views
		for _, v := range ses.views {
			s.version = max(s.version, v.Version)
		}
		ses.agent = minyan.New(minyan.Options{
			Model:    anthropic.Chat("claude-opus-5-6"), // reads ANTHROPIC_API_KEY
			Messages: was.Messages,
			Tools:    s.tools(ses),
			Loop: minyan.LoopConfig{
				Stream:        stream,
				MaxTurns:      12,
				StreamOptions: minyan.StreamOptions{PromptCaching: true},
			},
		})
	}
	return s, nil
}

// save writes everything to the file, through a second one so that a crash leaves the old state.
func (s *server) save() {
	if s.file == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := saved{Records: map[string][]*row{}, Sessions: map[string]savedSession{}}
	for _, src := range s.db.sources {
		now.Records[src.name] = src.rows
	}
	for _, ses := range s.sessions {
		now.Sessions[ses.ID] = savedSession{Messages: ses.agent.Messages(), Views: ses.views}
	}
	b, err := json.Marshal(now)
	err = cmp.Or(err, os.MkdirAll(filepath.Dir(s.file), 0o700))
	err = cmp.Or(err, os.WriteFile(s.file+".new", b, 0o600))
	if err = cmp.Or(err, os.Rename(s.file+".new", s.file)); err != nil {
		log.Printf("not saved: %v", err)
	}
}

// systemPrompt is the same all day, which keeps the prompt cache.
func (s *server) systemPrompt(ses *session) string {
	about := "This session covers the whole business."
	if ses.tag != "" {
		about = fmt.Sprintf("This session is about the %s %q. The tools only reach the records that belong to it.",
			strings.ToLower(ses.Type), ses.Name)
	}
	// Made from the components by npm run build. The model learns about a new one from here.
	language, err := dist.ReadFile("dist/openui-prompt.txt")
	if err != nil {
		panic(err) // the build in dist is not complete
	}
	return `You run the workspace of a real estate agent. The page has a chat and a canvas of views that you write.

When an answer is something to look at, compare or keep an eye on, write it with show_view, then say in
one or two sentences of plain text, without Markdown, what matters most. Don't repeat what the view shows.
To change a view, call show_view again with the same id and the whole program. Answer a simple question in
the chat, without a view. When the user tells you that something changed, save it with update_record.
Views on the page follow by themselves.

` + about + " Today is " + s.db.today() + `.

# Records

` + s.db.describe() + `
In a condition on a date, write "today", "today+7" or "today-30" rather than the date itself: a view is
opened again on other days, and has to be right then too.

# Programs

The program of show_view is written in the language below. The only tool for Query is find_records, with
the same arguments as your own find_records tool. It returns {fields, rows}:
buyers = Query("find_records", {source: "customers", sort_by: "budget", desc: true}, {fields: [], rows: []})
There is no tool for Mutation, so never use it. Never write the values of records into a program.

` + string(language)
}

type showArgs struct {
	ID      string `json:"id" desc:"Short name for the view, e.g. waterfront-buyers. The same id replaces the view"`
	Title   string `json:"title" desc:"A few plain words, shown above the view"`
	Program string `json:"program" desc:"OpenUI Lang, starting with root = View(...)"`
}

type updateArgs struct {
	Source string `json:"source" enum:"customers,listings,deals,tasks"`
	ID     string `json:"id" desc:"The id of the record, from find_records"`
	Field  string `json:"field"`
	Value  string `json:"value" desc:"The new value. Numbers as digits only, dates as 2027-01-31 or today+7"`
}

// tools are the tools of one session. What the session can reach is fixed here and is not an argument:
// the model writes the arguments, so it could be talked into another customer's records.
func (s *server) tools(ses *session) []minyan.Tool {
	return []minyan.Tool{
		{
			Name:        "show_view",
			Description: "Show a view on the user's canvas, or replace the one with the same id. The result says whether it works",
			Parameters:  minyan.SchemaFor[showArgs](),
			Execute: func(ctx context.Context, _ string, raw json.RawMessage, onUpdate func(minyan.ToolResult)) (minyan.ToolResult, error) {
				var a showArgs
				if err := json.Unmarshal(raw, &a); err != nil {
					return minyan.ToolResult{}, err
				}
				version, problems := s.show(ses, a)
				defer s.forget(version)
				onUpdate(minyan.TextResult("Shown, being checked", nil)) // prompt sends it to the page
				select {
				case found := <-problems:
					if len(found) > 0 {
						return minyan.ToolResult{}, errors.New("the view has mistakes, show it again without them:\n- " + strings.Join(found, "\n- "))
					}
					return minyan.TextResult("Shown, and it works.", nil), nil
				case <-time.After(s.checkTime):
					return minyan.TextResult("Shown, but the page did not say whether it works.", nil), nil
				case <-ctx.Done():
					return minyan.ToolResult{}, ctx.Err()
				}
			},
		},
		minyan.NewTool("find_records", "Read records without showing them. Call it before you say something about them",
			func(_ context.Context, q query) (string, error) {
				s.mu.Lock()
				defer s.mu.Unlock()
				found, err := s.db.run(q, ses.tag)
				if err != nil {
					return "", err
				}
				b, err := json.Marshal(found.Rows)
				return string(b), err
			}),
		// This writes to sample data. For real records, ask the user first: see the approval plugin in
		// examples/plugin.
		minyan.NewTool("update_record", "Change one field of a record",
			func(_ context.Context, a updateArgs) (string, error) {
				s.mu.Lock()
				defer s.mu.Unlock()
				return "Saved.", s.db.update(a, ses.tag)
			}),
	}
}

// show adds or replaces a view, and returns where the page's check of it will arrive.
func (s *server) show(ses *session, a showArgs) (version int, problems <-chan []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version++
	v := view{ID: a.ID, Title: a.Title, Program: a.Program, Version: s.version}
	if i := slices.IndexFunc(ses.views, func(old view) bool { return old.ID == v.ID }); i >= 0 {
		ses.views[i] = v
	} else {
		ses.views = append(ses.views, v)
	}
	c := make(chan []string, 1)
	s.checking[v.Version] = c
	return v.Version, c
}

func (s *server) forget(version int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.checking, version)
}

func (s *server) viewsOf(ses *session) []view {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]view{}, ses.views...)
}

// partialArgs reads the arguments of a show_view call that is still being written, whose last value is
// a text that has not ended.
func partialArgs(args string) (a showArgs, ok bool) {
	// The last few bytes can be half an escape or half a letter.
	for cut := 0; cut <= 6 && cut < len(args); cut++ {
		a = showArgs{}
		if json.Unmarshal([]byte(args[:len(args)-cut]+`"}`), &a) == nil {
			return a, true
		}
	}
	return a, false
}

// handler returns the page and its API:
//
//	GET    /api/sessions                             the sessions, without what is in them
//	GET    /api/sessions/{id}                        {"chat", "views"}
//	POST   /api/sessions/{id}/prompt                 {"text"}  the reply streams back, see prompt
//	POST   /api/sessions/{id}/records                a query; answers {"fields", "rows"}
//	POST   /api/sessions/{id}/check                  {"version", "problems"}  how a view turned out
//	DELETE /api/sessions/{id}/views/{view}           close a view
func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(dist, "dist")
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/sessions", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, s.sessions) })
	mux.HandleFunc("GET /api/sessions/{id}", s.withSession(s.getSession))
	mux.HandleFunc("POST /api/sessions/{id}/prompt", s.withSession(s.prompt))
	mux.HandleFunc("POST /api/sessions/{id}/records", s.withSession(s.records))
	mux.HandleFunc("POST /api/sessions/{id}/check", s.withSession(s.check))
	mux.HandleFunc("DELETE /api/sessions/{id}/views/{view}", s.withSession(s.closeView))
	// Web pages open on this machine must not be able to spend your API key.
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *server) withSession(h func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		i := slices.IndexFunc(s.sessions, func(ses *session) bool { return ses.ID == r.PathValue("id") })
		if i < 0 {
			http.NotFound(w, r)
			return
		}
		h(w, r, s.sessions[i])
	}
}

// item is one entry of the chat: what the user or the model said, or a step the model took.
type item struct {
	Kind string `json:"kind"` // user, text or step
	Text string `json:"text,omitempty"`
	*step
}

type step struct {
	ID     string `json:"id"`
	Tool   string `json:"tool"`
	Label  string `json:"label,omitempty"`
	Status string `json:"status"` // running, done or error
}

// stepLabel says what a tool call is about, for the user.
func stepLabel(tool string, args json.RawMessage) string {
	var a struct {
		Title, Source, Field string
	}
	_ = json.Unmarshal(args, &a)
	switch tool {
	case "show_view":
		return a.Title
	case "find_records":
		return a.Source
	default:
		return strings.ReplaceAll(a.Field, "_", " ")
	}
}

func (s *server) getSession(w http.ResponseWriter, _ *http.Request, ses *session) {
	chat := []item{}
	steps := map[string]*step{}
	for _, m := range ses.agent.Messages() {
		switch m.Role {
		case minyan.RoleUser:
			chat = append(chat, item{Kind: "user", Text: m.Text()})
		case minyan.RoleAssistant:
			if text := m.Text(); text != "" {
				chat = append(chat, item{Kind: "text", Text: text})
			}
			for _, c := range m.ToolCalls() {
				st := &step{ID: c.ID, Tool: c.Name, Label: stepLabel(c.Name, c.Arguments), Status: "error"}
				steps[c.ID] = st
				chat = append(chat, item{Kind: "step", step: st})
			}
		case minyan.RoleToolResult:
			if st := steps[m.ToolCallID]; st != nil && !m.IsError {
				st.Status = "done"
			}
		}
	}
	writeJSON(w, map[string]any{"chat": chat, "views": s.viewsOf(ses)})
}

func (s *server) closeView(w http.ResponseWriter, r *http.Request, ses *session) {
	s.mu.Lock()
	ses.views = slices.DeleteFunc(ses.views, func(v view) bool { return v.ID == r.PathValue("view") })
	s.mu.Unlock()
	s.save()
	w.WriteHeader(http.StatusNoContent)
}

var querySchema = minyan.SchemaFor[query]()

// records runs a Query of a view.
func (s *server) records(w http.ResponseWriter, r *http.Request, ses *session) {
	var raw json.RawMessage
	var q query
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&raw)
	if err == nil {
		err = minyan.ValidateArgs(querySchema, raw)
	}
	if err == nil {
		err = json.Unmarshal(raw, &q)
	}
	var found result
	if err == nil {
		s.mu.Lock()
		found, err = s.db.run(q, ses.tag)
		s.mu.Unlock()
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest) // for the model, by way of check
		return
	}
	writeJSON(w, found)
}

func (s *server) check(w http.ResponseWriter, r *http.Request, _ *session) {
	var in struct {
		Version  int
		Problems []string
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	c := s.checking[in.Version]
	delete(s.checking, in.Version) // the first page to answer decides
	s.mu.Unlock()
	if c != nil {
		c <- in.Problems
	}
	w.WriteHeader(http.StatusNoContent)
}

// prompt answers with server-sent events: {"text"} for each piece of the reply, {"step"} when a tool
// call starts, runs and ends, {"draft"} each time a view being written gets another line, {"views"}
// with all views when one is written, {"changed"} when records are, and {"done"} or {"error"} at the end.
func (s *server) prompt(w http.ResponseWriter, r *http.Request, ses *session) {
	var in struct{ Text string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil || in.Text == "" {
		http.Error(w, `send {"text": "..."}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	send := func(key string, value any) {
		b, _ := json.Marshal(map[string]any{key: value})
		fmt.Fprintf(w, "data: %s\n\n", b)
		_ = http.NewResponseController(w).Flush()
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	defer s.save()
	ses.agent.SetSystemPrompt(s.systemPrompt(ses))
	var args string // of the show_view call being written
	lines := 0      // how many of its lines are on the page
	for e, err := range ses.agent.Stream(ctx, in.Text) {
		if err != nil {
			if r.Context().Err() != nil {
				return // the user pressed stop, or left
			}
			log.Print(err)
			switch {
			case errors.Is(err, minyan.ErrBusy):
				send("error", "This session is still working on the last request.")
			default:
				send("error", "The model did not answer. The log has the reason.")
			}
			return
		}
		if text := e.TextDelta(); text != "" {
			send("text", text)
		}
		if a := e.AssistantEvent; a != nil {
			switch a.Type {
			case minyan.StreamToolCallStart:
				args, lines = "", 0
				send("step", step{ID: a.ToolCallID, Tool: a.ToolName, Status: "running"})
			case minyan.StreamToolCallDelta:
				if a.ToolName != "show_view" {
					break
				}
				args += a.Delta
				if d, ok := partialArgs(args); ok {
					if n := strings.Count(d.Program, "\n"); n > lines {
						lines = n
						send("draft", view{ID: d.ID, Title: d.Title, Program: d.Program[:strings.LastIndex(d.Program, "\n")]})
					}
				}
			}
		}
		switch e.Type {
		case minyan.EventToolStart:
			send("step", step{ID: e.ToolCallID, Tool: e.ToolName, Label: stepLabel(e.ToolName, e.Args), Status: "running"})
		case minyan.EventToolUpdate:
			if e.ToolName == "show_view" {
				send("views", s.viewsOf(ses)) // the page answers with check
			}
		case minyan.EventToolEnd:
			status := "done"
			if e.IsError {
				status = "error"
			}
			send("step", step{ID: e.ToolCallID, Tool: e.ToolName, Status: status})
			if e.ToolName == "update_record" {
				send("changed", true)
			}
		}
	}
	send("done", true)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on")
	demo := flag.Bool("demo", false, "answer the suggested questions from a script, without a model")
	home, _ := os.UserHomeDir()
	file := flag.String("file", filepath.Join(home, ".minyan", "workspace.json"), "where records, chats and views are saved; -demo saves only if you set it")
	flag.Parse()
	stream := minyan.StreamFn(minyan.GoaiStream)
	if *demo {
		stream = demoModel(25 * time.Millisecond)
		set := false
		flag.Visit(func(f *flag.Flag) { set = set || f.Name == "file" })
		if !set {
			*file = ""
		}
	} else if os.Getenv("ANTHROPIC_API_KEY") == "" {
		log.Fatal("set ANTHROPIC_API_KEY, or use -demo")
	}
	s, err := newServer(stream, *file)
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{Addr: *addr, Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("open http://%s", srv.Addr)
	log.Fatal(srv.ListenAndServe())
}
