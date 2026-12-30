package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// model is one choice in the model picker.
type model struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	new  func(id string) provider.LanguageModel
}

// models lists what the user can pick; the first is the default. Any goai provider works here,
// but reasoning is signed by the vendor that wrote it: to move one conversation between vendors,
// drop the reasoning parts of earlier messages in a LoopConfig.TransformContext hook.
var models = []model{
	{"claude-haiku-5-5", "Haiku 5.5", claude},
	{"claude-opus-5-6", "Opus 5.6", claude},
	{"claude-sonnet-5-6", "Sonnet 5.6", claude},
	{"claude-fable-5-2", "Fable 5.2", claude},
}

func claude(id string) provider.LanguageModel { return anthropic.Chat(id) }

func findModel(id string) (model, bool) {
	i := slices.IndexFunc(models, func(m model) bool { return m.ID == id })
	if i < 0 {
		return model{}, false
	}
	return models[i], true
}

var (
	errNotFound     = errors.New("conversation not found")
	errBusy         = errors.New("a reply is still in progress")
	errUnknownModel = errors.New("unknown model")
)

// chat is one open conversation: an agent, and the file its transcript is saved to.
type chat struct {
	id      string
	agent   *minyan.Agent
	file    *os.File
	uploads string // folder of the attached files

	mu         sync.Mutex // guards the fields below, and changing the model against starting a run
	model      string
	running    bool
	messages   []minyan.Message // the agent's transcript, in step with the updates sent
	live       minyan.Parts     // what has arrived of the message being written
	compacting bool
	queued     []minyan.Message // sent during a reply, and not seen by the model yet
	watchers   map[chan update]struct{}
	window     int
}

// update is what the page receives while a reply is being written.
type update struct {
	Type    string          `json:"type"` // snapshot, text, thinking, compacting, message, queued, error, done
	Text    string          `json:"text,omitempty"`
	Message *minyan.Message `json:"message,omitempty"`
	Chat    *snapshot       `json:"chat,omitempty"`
}

// snapshot is a conversation at one moment, including the message being written.
type snapshot struct {
	ID         string           `json:"id"`
	Model      string           `json:"model"`
	Running    bool             `json:"running"`
	Messages   []minyan.Message `json:"messages"`
	Live       minyan.Parts     `json:"live"`
	Queued     []minyan.Message `json:"queued"`
	Compacting bool             `json:"compacting"`
	Window     int              `json:"window"` // context window in tokens
}

func (c *chat) snapshot() snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked()
}

func (c *chat) snapshotLocked() snapshot {
	return snapshot{ID: c.id, Model: c.model, Running: c.running, Compacting: c.compacting, Window: c.window,
		Messages: append([]minyan.Message{}, c.messages...), Live: slices.Clone(c.live),
		Queued: append([]minyan.Message{}, c.queued...)}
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
	case "error":
		c.compacting = false
	case "done":
		c.live, c.compacting, c.running = nil, false, false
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
	m, ok := findModel(id)
	if !ok {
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
	msg := minyan.LinkMessages(c.agent.Messages(), modelChangeMessage(id))[0]
	if err := appendMessage(c.file, msg); err != nil {
		return err
	}
	if err := c.agent.AppendMessages(msg); err != nil {
		return err
	}
	c.agent.SetModel(m.new(id))
	c.model, c.messages = id, c.agent.Messages()
	return nil
}

// begin claims the conversation to answer msg and returns the updates; the caller goes on with send,
// which releases it. While a reply is in progress it queues msg instead and returns nil: the model
// gets it at its next step, and the pages that watch the reply see it there.
//
// The queue is the chat's own, not Agent.Steer, so that the page can show what is waiting, and so
// that c.mu covers both "is a reply in progress?" and the queue: no message can slip in between the
// last look at the queue and the end of the reply.
func (c *chat) begin(msg minyan.Message) chan update {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running {
		// The ID it will have in the transcript, so the page can tell when it got there.
		msg = minyan.LinkMessages(nil, msg)[0]
		c.emitLocked(update{Type: "queued", Message: &msg})
		return nil
	}
	c.running = true
	return c.watchLocked()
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
	save := func(e minyan.Event) {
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
			if err := appendMessage(c.file, *e.Message); err != nil {
				c.emit(update{Type: "error", Text: "This message was not saved: " + err.Error()})
			}
			c.emit(update{Type: "message", Message: e.Message})
		}
	}
	for next := []minyan.Message{msg}; len(next) > 0; next = c.finish() {
		// Unsubscribe before finish: from then on the next reply can start, and with this one still
		// subscribed its messages would be saved twice.
		unsubscribe := c.agent.Subscribe(save)
		_, err := c.agent.Send(ctx, next...)
		unsubscribe()
		// The page shows a failed model call from its message.
		var failed *minyan.RunError
		if err != nil && !errors.As(err, &failed) {
			c.emit(update{Type: "error", Text: err.Error()})
		}
	}
}

// chats opens conversations on demand and keeps them open.
type chats struct {
	ctx    context.Context // canceled on shutdown; runs use it, not the request's context
	dir    string
	stream minyan.StreamFn
	window int // context window in tokens; longer conversations are compacted
	runs   sync.WaitGroup

	mu   sync.Mutex
	open map[string]*chat
}

func newChats(ctx context.Context, dir string, stream minyan.StreamFn, window int) *chats {
	return &chats{ctx: ctx, dir: dir, stream: stream, window: window, open: map[string]*chat{}}
}

func (s *chats) wait() { s.runs.Wait() }

func (s *chats) path(id string) string { return filepath.Join(s.dir, id+".jsonl") }

// create starts an empty conversation. Its id is the start time.
func (s *chats) create(modelID string) (*chat, error) {
	if _, ok := findModel(modelID); !ok {
		return nil, errUnknownModel
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := time.Now().Format("20060102-150405.000")
	f, err := os.OpenFile(s.path(id), os.O_CREATE|os.O_EXCL|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	first := minyan.LinkMessages(nil, modelChangeMessage(modelID))[0]
	if err := appendMessage(f, first); err != nil {
		f.Close()
		return nil, err
	}
	return s.start(id, f, []minyan.Message{first}), nil
}

var validID = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]*$`) // never a path

// get returns an open conversation, or opens it from disk.
func (s *chats) get(id string) (*chat, error) {
	if !validID.MatchString(id) {
		return nil, errNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.open[id]; c != nil {
		return c, nil
	}
	msgs, size, err := readTranscript(s.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := os.Truncate(s.path(id), size); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(s.path(id), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return s.start(id, f, msgs), nil
}

// start builds the agent for a transcript. s.mu is held.
func (s *chats) start(id string, f *os.File, msgs []minyan.Message) *chat {
	m, ok := findModel(currentModel(msgs))
	if !ok { // saved by chat-persist, or with a model that is no longer offered
		m = models[0]
	}
	c := &chat{id: id, file: f, uploads: filepath.Join(s.dir, "uploads", id), model: m.ID, window: s.window, watchers: map[chan update]struct{}{}}
	c.agent = minyan.New(minyan.Options{
		Model:        m.new(m.ID),
		SystemPrompt: "You are chatting with the user in a web page. Keep answers short. Markdown is rendered.",
		Tools:        fakeTools(),
		Plugins:      []minyan.Plugin{filesPlugin(c.uploads)},
		Messages:     msgs,
		Loop: minyan.LoopConfig{
			Stream:          s.stream,
			StreamOptions:   minyan.StreamOptions{PromptCaching: true},
			Compaction:      minyan.Compaction{ContextWindow: s.window},
			ToolResultFiles: true, // filesPlugin needs it for images and PDFs
			// Messages sent during a reply.
			GetSteeringMessages: []minyan.GetMessagesHook{c.takeQueued},
		},
	})
	c.messages = c.agent.Messages()
	s.open[id] = c
	return c
}

// summary is one row of the conversation list.
type summary struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Updated int64  `json:"updated"`
}

// list returns the saved conversations, most recently used first.
func (s *chats) list() ([]summary, error) {
	files, err := filepath.Glob(filepath.Join(s.dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	out := []summary{}
	for _, f := range files {
		row := summary{ID: strings.TrimSuffix(filepath.Base(f), ".jsonl")}
		msgs, _, err := readTranscript(f)
		if err != nil {
			row.Title = fmt.Sprintf("Unreadable: %s", filepath.Base(f))
		}
		for _, m := range msgs {
			row.Updated = m.Timestamp
			if row.Title == "" && m.Role == minyan.RoleUser {
				row.Title = messageTitle(m)
			}
		}
		if row.Title != "" { // empty when nothing was ever sent
			out = append(out, row)
		}
	}
	slices.SortFunc(out, func(a, b summary) int { return int(b.Updated - a.Updated) })
	return out, nil
}

func title(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 80 {
		return string(r[:80]) + "…"
	}
	return s
}
