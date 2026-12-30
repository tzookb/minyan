package minyan

import (
	"cmp"
	"context"
	"errors"
	"iter"
	"slices"
	"sync"

	"github.com/zendev-sh/goai"
)

// QueueMode controls how many queued messages are injected at a drain point.
type QueueMode string

const (
	QueueAll        QueueMode = "all"
	QueueOneAtATime QueueMode = "one-at-a-time"
)

type queue struct {
	mode  QueueMode
	items []Message
}

func (q *queue) drain() []Message {
	if len(q.items) == 0 {
		return nil
	}
	if q.mode == QueueAll {
		out := q.items
		q.items = nil
		return out
	}
	out := q.items[:1:1]
	q.items = q.items[1:]
	return out
}

// Options configure an Agent. Model is required: there is no default provider. Its credentials are
// set when you create it, for example with anthropic.WithAPIKey.
type Options struct {
	Model         Model
	SystemPrompt  string
	Tools         []Tool
	Messages      []Message
	ThinkingLevel ThinkingLevel
	SteeringMode  QueueMode // default one-at-a-time
	FollowUpMode  QueueMode // default one-at-a-time
	// Plugins add tools, hooks and instructions that belong together. They stay when SetTools or
	// SetSystemPrompt change the agent's own.
	Plugins []Plugin
	// Loop carries hooks and stream options. Model, ThinkingLevel and the queue callbacks are
	// set by the Agent.
	Loop LoopConfig
}

// Agent is the stateful wrapper around the loop: it owns the transcript, runs one loop at a time, and exposes
// steering and follow-up queues so callers can add messages while a run is in flight.
type Agent struct {
	mu        sync.Mutex
	opts      Options
	ctx       Context
	steering  queue
	followUp  queue
	listeners []listener
	nextID    int
	cancel    context.CancelFunc
	done      chan struct{}
	streaming bool
	lastError string
}

type listener struct {
	id int
	fn func(Event)
}

// ErrBusy is returned by Prompt and Continue while a run is active.
var ErrBusy = errors.New("agent is already processing a prompt; use Steer() or FollowUp() to queue messages, or wait for completion")

// ErrMaxTurns is returned by Prompt and Continue when LoopConfig.MaxTurns ended the run before the
// model was done. Every tool call in the transcript has its result, so Continue lets the model carry on
// with a new count. When it was a FinishTurn hook that wanted to go on after a finished reply, there
// is nothing to continue from: send a new Prompt.
var ErrMaxTurns = errors.New("the run reached its maximum number of turns")

// RunError is returned by Prompt and Continue when the run ended because a model call failed or was
// aborted. The failed turn is in the transcript, and the next Prompt carries on from there.
//
// It wraps the error of the model call, so errors.As finds an *APIError or *ContextOverflowError in
// it and errors.Is an ErrContentFilter.
type RunError struct {
	Reason  StopReason // StopError or StopAborted
	Message string     // the ErrorMessage of the failed turn
	cause   error
}

func (e *RunError) Error() string {
	if e.Message == "" {
		return "the model call failed"
	}
	return e.Message
}

// Unwrap returns the error of the model call, or nil if the stream function gave only a text. For an
// aborted run it is context.DeadlineExceeded when the ctx passed to Prompt timed out, else
// context.Canceled.
func (e *RunError) Unwrap() error { return e.cause }

// APIError is a vendor's refusal of a request. StatusCode tells a bad key (401) from a rate limit
// (429); it is 0 when the vendor reported the error in the middle of a reply. ResponseBody can repeat
// parts of the request, so don't show it to users.
type APIError = goai.APIError

// ContextOverflowError means that the conversation is too long for the model. See Compaction.
type ContextOverflowError = goai.ContextOverflowError

// ErrContentFilter means that the vendor's content filter blocked the reply or cut it off. The
// blocked question stays in the transcript, so asking again is likely to be blocked too.
var ErrContentFilter = errors.New("the vendor's content filter blocked the reply")

// New creates an agent.
func New(o Options) *Agent {
	if o.SteeringMode == "" {
		o.SteeringMode = QueueOneAtATime
	}
	if o.FollowUpMode == "" {
		o.FollowUpMode = QueueOneAtATime
	}
	o.Plugins = slices.Clone(o.Plugins)
	o.Loop = addHooks(o.Loop, o.Plugins)
	a := &Agent{
		opts:     o,
		ctx:      Context{SystemPrompt: o.SystemPrompt, Tools: o.Tools, Messages: append([]Message(nil), identify(o.Messages)...)},
		steering: queue{mode: o.SteeringMode},
		followUp: queue{mode: o.FollowUpMode},
	}
	for _, p := range o.Plugins {
		if p.OnEvent != nil {
			a.Subscribe(p.OnEvent)
		}
	}
	return a
}

// Subscribe registers a listener for every run and returns an unsubscribe func. To read the events
// of a single run, use Stream.
//
// Listeners get one event at a time, though not always on the same goroutine: a tool's events may
// come from the tool's. The run waits for them, so a slow listener slows down the reply.
func (a *Agent) Subscribe(fn func(Event)) func() {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := a.nextID
	a.nextID++
	a.listeners = append(a.listeners, listener{id, fn})
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		for i, l := range a.listeners {
			if l.id == id {
				a.listeners = append(a.listeners[:i:i], a.listeners[i+1:]...)
				return
			}
		}
	}
}

// Steer queues a user message for the next model call: after the reply being written and its tool
// calls, which it doesn't interrupt. If that reply would have been the last, the run goes on.
//
// The message joins the transcript, with a message_end event, when the run takes it. One that comes
// too late, or whose run is aborted, stays queued for the next Prompt or Continue; see
// HasQueuedMessages.
func (a *Agent) Steer(text string, attachments ...Part) {
	a.mu.Lock()
	a.steering.items = append(a.steering.items, User(text, attachments...))
	a.mu.Unlock()
}

// FollowUp queues a user message for when the agent would otherwise stop. Like Steer, it stays
// queued if no run takes it.
func (a *Agent) FollowUp(text string, attachments ...Part) {
	a.mu.Lock()
	a.followUp.items = append(a.followUp.items, User(text, attachments...))
	a.mu.Unlock()
}

// ClearQueues drops queued steering and follow-up messages.
func (a *Agent) ClearQueues() {
	a.mu.Lock()
	a.steering.items, a.followUp.items = nil, nil
	a.mu.Unlock()
}

// HasQueuedMessages reports whether steering or follow-up messages are waiting. Check it after a
// run: a message can arrive just as the run ends. Continue then answers it.
func (a *Agent) HasQueuedMessages() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.steering.items) > 0 || len(a.followUp.items) > 0
}

// Abort cancels the active run, if any.
func (a *Agent) Abort() {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	a.mu.Unlock()
}

// WaitForIdle blocks until the active run, if any, finishes.
func (a *Agent) WaitForIdle() {
	a.mu.Lock()
	d := a.done
	a.mu.Unlock()
	if d != nil {
		<-d
	}
}

// IsStreaming reports whether a run is active.
func (a *Agent) IsStreaming() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.streaming
}

// Messages returns a copy of the transcript.
func (a *Agent) Messages() []Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Message(nil), a.ctx.Messages...)
}

// LastError is the error message of the most recent failed or aborted turn.
func (a *Agent) LastError() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastError
}

// SetModel changes the model for future turns.
func (a *Agent) SetModel(m Model) { a.mu.Lock(); a.opts.Model = m; a.mu.Unlock() }

// SetTools replaces the agent's own tools for future runs. Those of its plugins stay.
func (a *Agent) SetTools(t []Tool) {
	a.mu.Lock()
	a.ctx.Tools = append([]Tool(nil), t...)
	a.mu.Unlock()
}

// SetSystemPrompt replaces the agent's own system prompt for future runs. What its plugins add stays.
func (a *Agent) SetSystemPrompt(s string) { a.mu.Lock(); a.ctx.SystemPrompt = s; a.mu.Unlock() }

// AppendMessages adds messages to the transcript without starting a run. It fails while a run
// is active; use Steer or FollowUp then.
func (a *Agent) AppendMessages(msgs ...Message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.streaming {
		return ErrBusy
	}
	a.ctx.Messages = append(a.ctx.Messages, LinkMessages(a.ctx.Messages, msgs...)...)
	return nil
}

// SetThinkingLevel changes the thinking level for future runs.
func (a *Agent) SetThinkingLevel(l ThinkingLevel) {
	a.mu.Lock()
	a.opts.ThinkingLevel = l
	a.mu.Unlock()
}

// ThinkingLevel returns the current thinking level.
func (a *Agent) ThinkingLevel() ThinkingLevel {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.opts.ThinkingLevel
}

// Model returns the current model.
func (a *Agent) Model() Model { a.mu.Lock(); defer a.mu.Unlock(); return a.opts.Model }

// SystemPrompt returns the agent's own system prompt, without what its plugins add.
func (a *Agent) SystemPrompt() string { a.mu.Lock(); defer a.mu.Unlock(); return a.ctx.SystemPrompt }

// Tools returns the agent's own tools, without those of its plugins.
func (a *Agent) Tools() []Tool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Tool(nil), a.ctx.Tools...)
}

// Reset clears the transcript, queues and error state.
func (a *Agent) Reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ctx.Messages = nil
	a.steering.items, a.followUp.items = nil, nil
	a.lastError = ""
}

// Prompt sends the agent a message, a text and any attachments made with Image or File, and blocks
// until the run ends. It returns the last thing the assistant said.
//
// The error is a *RunError when the model call failed or the run was aborted; the reply then holds
// what had arrived. It is ErrMaxTurns when LoopConfig.MaxTurns cut the run short. A tool that fails
// is not an error: the model sees it and goes on. Use a goroutine plus Steer, FollowUp and Abort for
// interactive use.
func (a *Agent) Prompt(ctx context.Context, text string, attachments ...Part) (Message, error) {
	return a.Send(ctx, User(text, attachments...))
}

// Send is Prompt for messages you built yourself, or several at once.
func (a *Agent) Send(ctx context.Context, msgs ...Message) (Message, error) {
	return a.exclusive(ctx, func(runCtx context.Context, c *Context, cfg LoopConfig, emit EventSink) error {
		_, err := runPrompts(runCtx, msgs, c, cfg, emit)
		return err
	})
}

// Stream is Prompt as an iterator over the events of the run, for use with range:
//
//	for e, err := range a.Stream(ctx, "Umbrella today?") {
//		if err != nil {
//			return err
//		}
//		fmt.Print(e.TextDelta())
//	}
//
// The run starts when the loop does; ranging again sends the prompt again. An error is the one
// Prompt would return, and comes last, with an empty Event. The run waits for the loop body, which
// can call Steer, FollowUp and Abort. Leaving the loop early aborts the run and waits for it to end,
// so the agent is ready for the next prompt after the loop either way.
func (a *Agent) Stream(ctx context.Context, text string, attachments ...Part) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		ctx, cancel := context.WithCancel(ctx)
		// Tools emit from their own goroutines, but yield must run on the caller's.
		events := make(chan Event)
		var err error
		var panicked any
		go func() {
			defer close(events)
			defer func() { panicked = recover() }()
			_, err = a.exclusive(ctx, func(runCtx context.Context, c *Context, cfg LoopConfig, emit EventSink) error {
				_, err := runPrompts(runCtx, []Message{User(text, attachments...)}, c, cfg, func(e Event) {
					emit(e)
					events <- e
				})
				return err
			})
		}()
		defer func() {
			cancel()
			for range events { // unblocks the run when the loop was left early
			}
			if panicked != nil {
				panic(panicked) // a hook's panic belongs to the caller, as with Prompt
			}
		}()
		for e := range events {
			if !yield(e, nil) {
				return
			}
		}
		if err != nil {
			yield(Event{}, err)
		}
	}
}

// Continue resumes from the current transcript (after an error, or to drain queued messages). It
// returns the same as Prompt.
func (a *Agent) Continue(ctx context.Context) (Message, error) {
	return a.exclusive(ctx, func(runCtx context.Context, c *Context, cfg LoopConfig, emit EventSink) error {
		// After a finished reply the queued messages become the new prompt.
		if endsWithReply(c.Messages) {
			if queued := a.drainQueued(); len(queued) > 0 {
				_, err := runPrompts(runCtx, queued, c, cfg, emit)
				return err
			}
		}
		_, err := RunLoopContinue(runCtx, c, cfg, emit)
		return err
	})
}

// drain returns a hook that takes the next messages from q.
func (a *Agent) drain(q *queue) GetMessagesHook {
	return func() []Message {
		a.mu.Lock()
		defer a.mu.Unlock()
		return q.drain()
	}
}

// drainQueued takes the next steering messages, or the next follow-ups when there are none.
func (a *Agent) drainQueued() []Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	if queued := a.steering.drain(); len(queued) > 0 {
		return queued
	}
	return a.followUp.drain()
}

// Compact replaces the older messages with a summary now, whether or not Compaction.ContextWindow
// is set. instructions is optional and tells the summarizer what to focus on. It fails with
// ErrBusy while a run is active, and with ErrNothingToCompact when the conversation is short.
func (a *Agent) Compact(ctx context.Context, instructions string) error {
	_, err := a.exclusive(ctx, func(runCtx context.Context, c *Context, cfg LoopConfig, emit EventSink) error {
		_, err := compact(runCtx, c, cfg.withDefaults(), CompactManual, instructions, emit)
		return err
	})
	return err
}

// exclusive runs fn as the agent's only activity, on a copy of its context. It returns the last
// assistant message fn added.
func (a *Agent) exclusive(ctx context.Context, fn func(context.Context, *Context, LoopConfig, EventSink) error) (Message, error) {
	a.mu.Lock()
	if a.streaming {
		a.mu.Unlock()
		return Message{}, ErrBusy
	}
	if a.opts.Model == nil {
		a.mu.Unlock()
		return Message{}, errors.New("no model configured")
	}
	// The loop works on a private copy; the transcript is committed from message_end events so
	// readers never observe a half-built context.
	c, err := addPlugins(Context{SystemPrompt: a.ctx.SystemPrompt, Tools: a.ctx.Tools, Messages: append([]Message(nil), a.ctx.Messages...)}, a.opts.Plugins)
	if err != nil {
		a.mu.Unlock()
		return Message{}, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	a.cancel = cancel
	a.done = make(chan struct{})
	a.streaming = true
	a.lastError = ""
	cfg := a.opts.Loop
	cfg.Model = a.opts.Model
	cfg.ThinkingLevel = a.opts.ThinkingLevel
	cfg.GetSteeringMessages = slices.Concat([]GetMessagesHook{a.drain(&a.steering)}, cfg.GetSteeringMessages)
	cfg.GetFollowUpMessages = slices.Concat([]GetMessagesHook{a.drain(&a.followUp)}, cfg.GetFollowUpMessages)
	a.mu.Unlock()

	defer func() {
		cancel()
		a.mu.Lock()
		a.streaming = false
		a.cancel = nil
		close(a.done)
		a.done = nil
		a.mu.Unlock()
	}()

	var reply Message
	var failed *RunError
	emit := func(e Event) {
		if e.Type == EventMessageEnd && e.Message != nil {
			a.mu.Lock()
			a.ctx.Messages = append(a.ctx.Messages, *e.Message)
			if e.Message.Role == RoleAssistant {
				reply = *e.Message
				a.lastError, failed = "", nil // a retry after a compaction clears the error before it
				if e.Message.StopReason == StopError || e.Message.StopReason == StopAborted {
					failed = &RunError{Reason: e.Message.StopReason, Message: e.Message.ErrorMessage, cause: e.Message.Err}
					if failed.Reason == StopAborted {
						failed.cause = cmp.Or(ctx.Err(), context.Canceled)
					}
					a.lastError = failed.Error()
				}
			}
			a.mu.Unlock()
		}
		a.mu.Lock()
		ls := make([]func(Event), 0, len(a.listeners))
		for _, l := range a.listeners {
			ls = append(ls, l.fn)
		}
		a.mu.Unlock()
		for _, l := range ls {
			l(e)
		}
	}

	if err := fn(runCtx, &c, cfg, emit); err != nil {
		return reply, err
	}
	if failed != nil {
		return reply, failed
	}
	return reply, nil
}
