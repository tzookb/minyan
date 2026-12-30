// Package chat is the chat that the apps in this repo share: the page (ui/, built into dist/), its HTTP
// API, and the agent runs behind it. An app gives it models, tools and a place to keep conversations.
//
// chat.go is where it uses the library, files.go keeps attached files and lets the model open them,
// server.go is the HTTP API, store.go says how conversations are saved, and local.go gets small local
// models to work.
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
)

// Model is one choice in the model picker.
type Model struct {
	// ID is saved with the conversation. Models of several vendors need the vendor in front, as in
	// "openai/gpt-6": what comes before the first slash tells whose reasoning a reply holds.
	ID   string `json:"id"`
	Name string `json:"name"`
	// Group is the heading it is listed under, such as the vendor's name. Empty is fine for one vendor.
	Group string `json:"group,omitempty"`
	// Window is the context window in tokens. Longer conversations are compacted; 0 never does.
	Window int `json:"-"`
	// New makes the model for a run. An error is shown to the user, for example that a key is missing.
	New func() (minyan.Model, error) `json:"-"`
}

func vendorOf(id string) string {
	vendor, _, ok := strings.Cut(id, "/")
	if !ok {
		return ""
	}
	return vendor
}

// Options is what an app brings to the chat.
type Options struct {
	Store Store
	// Uploads is the folder for attached files. Each conversation gets a folder in it.
	Uploads string
	// Models are the models to pick from, the default first. It is asked again and again, so the list
	// can change while the app runs.
	Models func() []Model
	// Agent returns the system prompt, tools, plugins and loop settings of a run in conversation c. It
	// is asked at the start of every run, so changes count from the next message. The model, the
	// transcript, compaction and the tool that reads attached files are added to it.
	Agent func(c Chat) minyan.Options
	// Approvals decides which tool calls wait for the user's yes. Nil runs them all.
	Approvals Approvals
	// Page is what the page shows of the app around the chat.
	Page Page
}

// Chat is the conversation a run is for.
type Chat struct {
	ID    string
	Model Model
	// Folder has the attached files. It is made when the first one arrives.
	Folder string
}

// Approvals decides which tool calls need a yes.
type Approvals interface {
	NeedsApproval(tool string) bool
	// AlwaysAllow is called when the user doesn't want to be asked about this tool again.
	AlwaysAllow(tool string) error
}

// Page is what the page shows of the app around the chat. The zero value works.
type Page struct {
	// Title and Text greet the user on an empty page.
	Title string `json:"title"`
	Text  string `json:"text"`
	// Suggestions are first messages to pick from.
	Suggestions []string `json:"suggestions,omitempty"`
	// Settings shows the settings screen. The app has to serve what it needs, see ui/src/lib/settings.ts.
	Settings bool `json:"settings,omitempty"`
	// Native tells the page that it is in a Wails window. It then gets the updates of a reply from the
	// Wails stream "watch" (it sends a conversation's id, and the app answers with Server.Watch), and
	// opens links with POST /api/open.
	Native bool `json:"native,omitempty"`
}

var (
	errNotFound     = errors.New("conversation not found")
	errBusy         = errors.New("a reply is still in progress")
	errUnknownModel = errors.New("this model is not available: choose another one")
)

// chat is one open conversation.
type chat struct {
	id      string
	app     *Server
	uploads string // folder of the attached files

	mu         sync.Mutex // guards the fields below, and changing the model against starting a run
	model      string
	running    bool
	deleted    bool
	stop       context.CancelFunc // stops the reply in progress
	messages   []minyan.Message   // the saved transcript, in step with the updates sent
	live       minyan.Parts       // what has arrived of the message being written
	compacting bool
	queued     []minyan.Message // sent during a reply, and not seen by the model yet
	asking     []question       // tool calls that wait for the user's yes
	asked      int
	watchers   map[chan update]struct{}
}

// question is a tool call that waits for the user's yes.
type question struct {
	ID     string          `json:"id"`
	Tool   string          `json:"tool"`
	Args   json.RawMessage `json:"args"`
	answer chan answer
}

type answer struct{ Allow, Always bool }

// update is what the page receives while a reply is being written.
type update struct {
	Type    string          `json:"type"` // snapshot, text, thinking, compacting, message, queued, ask, answered, error, done
	Text    string          `json:"text,omitempty"`
	Message *minyan.Message `json:"message,omitempty"`
	Chat    *snapshot       `json:"chat,omitempty"`
	Ask     *question       `json:"ask,omitempty"`
}

// snapshot is a conversation at one moment, including the message being written.
type snapshot struct {
	ID         string           `json:"id"`
	Model      string           `json:"model"`
	Running    bool             `json:"running"`
	Messages   []minyan.Message `json:"messages"`
	Live       minyan.Parts     `json:"live"`
	Queued     []minyan.Message `json:"queued"`
	Asking     []question       `json:"asking"`
	Compacting bool             `json:"compacting"`
	Window     int              `json:"window"` // context window in tokens
}

func (c *chat) snapshot() snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked()
}

func (c *chat) snapshotLocked() snapshot {
	return snapshot{ID: c.id, Model: c.model, Running: c.running, Compacting: c.compacting, Window: c.app.window(c.model),
		Messages: append([]minyan.Message{}, c.messages...), Live: slices.Clone(c.live),
		Queued: append([]minyan.Message{}, c.queued...), Asking: append([]question{}, c.asking...)}
}

// watch returns the conversation as it is now and a channel with every update after that. The
// channel is closed when the run ends, and at once when there is none.
func (c *chat) watch() (snapshot, chan update) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked(), c.watchLocked()
}

func (c *chat) watchLocked() chan update {
	ch := make(chan update, 1024)
	if !c.running {
		close(ch)
		return ch
	}
	c.watchers[ch] = struct{}{}
	return ch
}

func (c *chat) unwatch(ch chan update) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.watchers, ch)
}

// emit records an update and passes it to every page that is watching.
func (c *chat) emit(u update) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.emitLocked(u)
}

func (c *chat) emitLocked(u update) {
	switch u.Type {
	case "text":
		c.addLive(provider.PartText, u.Text)
	case "thinking":
		c.addLive(provider.PartReasoning, u.Text)
	case "compacting":
		c.compacting = true
	case "message":
		c.messages = append(c.messages, *u.Message)
		c.live, c.compacting = nil, false
	case "queued":
		c.queued = append(c.queued, *u.Message)
	case "ask":
		c.asking = append(c.asking, *u.Ask)
	case "answered":
		c.asking = slices.DeleteFunc(c.asking, func(q question) bool { return q.ID == u.Ask.ID })
	case "error":
		c.compacting = false
	case "done":
		c.live, c.compacting, c.running, c.asking = nil, false, false, nil
	}
	for ch := range c.watchers {
		select {
		case ch <- u:
		default:
			// A page that cannot keep up must not hold up the reply. It connects again.
			delete(c.watchers, ch)
			close(ch)
			continue
		}
		if u.Type == "done" {
			delete(c.watchers, ch)
			close(ch)
		}
	}
}

func (c *chat) addLive(t provider.PartType, text string) {
	if n := len(c.live); n > 0 && c.live[n-1].Type == t {
		c.live[n-1].Text += text
		return
	}
	c.live = append(c.live, provider.Part{Type: t, Text: text})
}

// setModel changes the model for the next prompt. The transcript stays, so the new model carries
// on the same conversation. The change is saved as a message of its own.
func (c *chat) setModel(id string) error {
	if _, ok := c.app.findModel(id); !ok {
		return errUnknownModel
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running {
		return errBusy
	}
	if c.model == id {
		return nil
	}
	msg := minyan.LinkMessages(c.messages, modelChangeMessage(id))[0]
	if err := c.app.opts.Store.Append(c.id, msg); err != nil {
		return err
	}
	c.model, c.messages = id, append(c.messages, msg)
	return nil
}

// begin claims the conversation to answer msg and returns the updates; the caller goes on with send,
// which releases it. While a reply is in progress it queues msg instead and returns nil: the model
// gets it at its next step, and the pages that watch the reply see it there.
//
// It fails when no reply can be started, so that the user can fix that and send msg again.
//
// The queue is the chat's own, not Agent.Steer, so that the page can show what is waiting, and so
// that c.mu covers both "is a reply in progress?" and the queue: no message can slip in between the
// last look at the queue and the end of the reply.
func (c *chat) begin(msg minyan.Message) (chan update, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.deleted {
		return nil, errNotFound
	}
	if c.running {
		// The ID it will have in the transcript, so the page can tell when it got there.
		msg = minyan.LinkMessages(nil, msg)[0]
		c.emitLocked(update{Type: "queued", Message: &msg})
		return nil, nil
	}
	m, ok := c.app.findModel(c.model)
	if !ok {
		return nil, errUnknownModel
	}
	if _, err := m.New(); err != nil {
		return nil, badRequest{err}
	}
	c.running = true
	return c.watchLocked(), nil
}

// takeQueued is the agent's GetSteeringMessages hook: it hands over the next queued message. The
// message is saved like any other, when it joins the transcript.
func (c *chat) takeQueued() []minyan.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.takeLocked()
}

func (c *chat) takeLocked() []minyan.Message {
	if len(c.queued) == 0 {
		return nil
	}
	next := c.queued[:1:1]
	c.queued = c.queued[1:]
	return next
}

// finish ends the reply, unless a message is still waiting: one that came as the run ended, or whose
// run was stopped. Then it returns that message to go on with.
func (c *chat) finish() []minyan.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	if next := c.takeLocked(); next != nil {
		return next
	}
	c.emitLocked(update{Type: "done"})
	return nil
}

// send answers msg and what is queued meanwhile, saves every message as it finishes, and emits the
// progress.
func (c *chat) send(ctx context.Context, msg minyan.Message) {
	for next := []minyan.Message{msg}; len(next) > 0; next = c.finish() {
		// An agent per run: finish lets the next reply start, and this agent must have no part in it.
		run, stop := context.WithCancel(ctx)
		c.mu.Lock()
		c.stop = stop
		c.mu.Unlock()
		err := c.run(run, next)
		stop()
		// The page shows a failed model call from its message.
		var failed *minyan.RunError
		if err != nil && !errors.As(err, &failed) {
			c.emit(update{Type: "error", Text: err.Error()})
		}
	}
}

func (c *chat) run(ctx context.Context, msgs []minyan.Message) error {
	agent, err := c.newAgent()
	if err != nil {
		// The settings changed since begin. Keep what the user wrote.
		for _, m := range msgs {
			c.mu.Lock()
			m = minyan.LinkMessages(c.messages, m)[0]
			c.mu.Unlock()
			c.add(m)
		}
		return err
	}
	agent.Subscribe(func(e minyan.Event) {
		switch e.Type {
		case minyan.EventMessageUpdate:
			if text := e.TextDelta(); text != "" {
				c.emit(update{Type: "text", Text: text})
			}
			if text := e.ThinkingDelta(); text != "" {
				c.emit(update{Type: "thinking", Text: text})
			}
		case minyan.EventCompactionStart:
			c.emit(update{Type: "compacting"})
		case minyan.EventCompactionEnd:
			if e.Compaction.Error != "" {
				c.emit(update{Type: "error", Text: e.Compaction.Error})
			}
		case minyan.EventMessageEnd:
			// Fires once per message added to the transcript: user, assistant, tool result and
			// compaction.
			c.add(*e.Message)
		}
	})
	_, err = agent.Send(ctx, msgs...)
	return err
}

// add saves a message and shows it.
func (c *chat) add(m minyan.Message) {
	if err := c.app.opts.Store.Append(c.id, m); err != nil {
		c.emit(update{Type: "error", Text: "This message was not saved: " + err.Error()})
	}
	c.emit(update{Type: "message", Message: &m})
}

// newAgent builds the agent for one run.
func (c *chat) newAgent() (*minyan.Agent, error) {
	c.mu.Lock()
	id, msgs := c.model, slices.Clone(c.messages)
	c.mu.Unlock()
	m, ok := c.app.findModel(id)
	if !ok {
		return nil, errUnknownModel
	}
	model, err := m.New()
	if err != nil {
		return nil, err
	}
	o := c.app.opts.Agent(Chat{ID: c.id, Model: m, Folder: c.uploads})
	o.Model, o.Messages = model, msgs
	o.Plugins = append(slices.Clone(o.Plugins), filesPlugin(c.uploads))
	o.Loop.Compaction.ContextWindow = m.Window
	o.Loop.ToolResultFiles = true // filesPlugin needs it for images and PDFs
	// Messages sent during a reply.
	o.Loop.GetSteeringMessages = append(slices.Clone(o.Loop.GetSteeringMessages), c.takeQueued)
	if foreign := foreignReplies(msgs, vendorOf(id)); len(foreign) > 0 {
		o.Loop.TransformContext = append(slices.Clone(o.Loop.TransformContext), translate(foreign))
	}
	if c.app.opts.Approvals != nil {
		// Last, so that the user sees the arguments the tool runs with.
		o.Loop.BeforeToolCall = append(slices.Clone(o.Loop.BeforeToolCall), c.approve)
	}
	return minyan.New(o), nil
}

// approve is a BeforeToolCall hook that waits for the user's yes.
func (c *chat) approve(ctx context.Context, call minyan.ToolCallContext) *minyan.BeforeToolCallResult {
	tool := call.ToolCall.Name
	if !c.app.opts.Approvals.NeedsApproval(tool) {
		return nil
	}
	c.mu.Lock()
	c.asked++
	// Not the call's own ID: small models repeat those, or leave them out.
	q := question{ID: strconv.Itoa(c.asked), Tool: tool, Args: call.Args, answer: make(chan answer, 1)}
	c.emitLocked(update{Type: "ask", Ask: &q})
	c.mu.Unlock()
	defer c.emit(update{Type: "answered", Ask: &q})
	select {
	case <-ctx.Done():
		return minyan.Block("Stopped")
	case a := <-q.answer:
		if !a.Allow {
			return minyan.Block("The user did not allow this call. Don't try it again; go on without it, or ask the user.")
		}
		if a.Always {
			if err := c.app.opts.Approvals.AlwaysAllow(tool); err != nil {
				c.emit(update{Type: "error", Text: err.Error()})
			}
		}
		return nil
	}
}

func (c *chat) answer(id string, a answer) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, q := range c.asking {
		if q.ID == id {
			select {
			case q.answer <- a:
			default: // answered in another window
			}
			return nil
		}
	}
	return errNotFound
}

func (c *chat) abort() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running && c.stop != nil {
		c.stop()
	}
}

// foreignReplies returns the IDs of the replies that another vendor's model wrote.
func foreignReplies(msgs []minyan.Message, vendor string) map[string]bool {
	out, wrote := map[string]bool{}, ""
	for _, m := range msgs {
		if id := currentModel([]minyan.Message{m}); id != "" {
			wrote = vendorOf(id)
		}
		if m.Role == minyan.RoleAssistant && wrote != vendor {
			out[m.ID] = true
		}
	}
	return out
}

// translate is a TransformContext hook that leaves what only the vendor that wrote it can read out of
// the given replies: signed reasoning, and data attached to the other parts.
func translate(foreign map[string]bool) minyan.TransformContextHook {
	return func(_ context.Context, msgs []minyan.Message) []minyan.Message {
		msgs = slices.Clone(msgs)
		for i, m := range msgs {
			if !foreign[m.ID] {
				continue
			}
			var content minyan.Parts
			for _, p := range m.Content {
				if p.Type == provider.PartReasoning {
					continue
				}
				p.ProviderOptions = nil
				content = append(content, p)
			}
			msgs[i].Content = content
		}
		return msgs
	}
}

// Server is the chat: an http.Handler with the page and its API, which keeps conversations open and
// runs their replies.
type Server struct {
	http.Handler
	ctx  context.Context // canceled on shutdown; runs use it, not the request's context
	opts Options
	runs sync.WaitGroup

	mu   sync.Mutex
	open map[string]*chat
}

// New returns a chat. Canceling ctx stops the replies in progress, which are saved as far as they got;
// then call Wait.
func New(ctx context.Context, o Options) *Server {
	s := &Server{ctx: ctx, opts: o, open: map[string]*chat{}}
	s.Handler = s.routes()
	return s
}

// Wait returns when no reply is in progress.
func (s *Server) Wait() { s.runs.Wait() }

func (s *Server) findModel(id string) (Model, bool) {
	models := s.opts.Models()
	i := slices.IndexFunc(models, func(m Model) bool { return m.ID == id })
	if i < 0 {
		return Model{}, false
	}
	return models[i], true
}

func (s *Server) window(model string) int {
	m, _ := s.findModel(model)
	return m.Window
}

// create starts an empty conversation. Its id is the start time.
func (s *Server) create(modelID string) (*chat, error) {
	if _, ok := s.findModel(modelID); !ok {
		return nil, errUnknownModel
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := time.Now().Format("20060102-150405.000")
	first := minyan.LinkMessages(nil, modelChangeMessage(modelID))[0]
	if err := s.opts.Store.Create(id, first); err != nil {
		return nil, err
	}
	return s.start(id, []minyan.Message{first}), nil
}

var validID = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]*$`) // never a path

// get returns an open conversation, or loads it.
func (s *Server) get(id string) (*chat, error) {
	if !validID.MatchString(id) {
		return nil, errNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.open[id]; c != nil {
		return c, nil
	}
	msgs, err := s.opts.Store.Load(id)
	if err != nil {
		return nil, err
	}
	return s.start(id, msgs), nil
}

// start opens a conversation. s.mu is held.
func (s *Server) start(id string, msgs []minyan.Message) *chat {
	model := currentModel(msgs)
	if _, ok := s.findModel(model); !ok && len(s.opts.Models()) > 0 {
		model = s.opts.Models()[0].ID // saved by chat-persist, or with a model that is no longer offered
	}
	c := &chat{id: id, app: s, uploads: filepath.Join(s.opts.Uploads, id), model: model,
		messages: msgs, watchers: map[chan update]struct{}{}}
	s.open[id] = c
	return c
}

// remove deletes a conversation with its attached files.
func (s *Server) remove(c *chat) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running {
		return errBusy
	}
	if err := s.opts.Store.Delete(c.id); err != nil {
		return err
	}
	c.deleted = true
	s.mu.Lock()
	delete(s.open, c.id)
	s.mu.Unlock()
	return os.RemoveAll(c.uploads)
}

// Title is the name of a conversation that starts with the user message m.
func Title(m minyan.Message) string { return messageTitle(m) }

func title(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 80 {
		return string(r[:80]) + "…"
	}
	return s
}
