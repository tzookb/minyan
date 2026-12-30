package minyan

import (
	"cmp"
	"context"
	"slices"
	"sync"
)

// RunLoop starts a run with new prompt messages. The prompts are appended
// to the context and announced with message events. It returns the messages added by the run.
// ctx cancellation aborts the run; the aborted turn is still recorded.
//
// It has no error to report LoopConfig.MaxTurns with: a run cut short by it ends without a final reply.
func RunLoop(ctx context.Context, prompts []Message, c *Context, cfg LoopConfig, emit EventSink) []Message {
	newMessages, _ := runPrompts(ctx, prompts, c, cfg, emit)
	return newMessages
}

// runPrompts is RunLoop with the error that Agent returns: ErrMaxTurns or nil.
func runPrompts(ctx context.Context, prompts []Message, c *Context, cfg LoopConfig, emit EventSink) ([]Message, error) {
	r := newRun(ctx, c, cfg, emit)
	r.add(prompts)
	err := r.loop()
	return r.added, err
}

// RunLoopContinue continues from the current context without a new message. It returns
// ErrNothingToContinue when the last message is an assistant message, unless its tool calls were never
// answered. With ErrMaxTurns it also returns the messages added so far.
func RunLoopContinue(ctx context.Context, c *Context, cfg LoopConfig, emit EventSink) ([]Message, error) {
	if len(c.Messages) == 0 || endsWithReply(c.Messages) {
		return nil, ErrNothingToContinue
	}
	r := newRun(ctx, c, cfg, emit)
	err := r.loop()
	return r.added, err
}

// endsWithReply reports whether the last message, not counting compactions, is the assistant's. One
// that waits for tool results is not a reply yet.
func endsWithReply(msgs []Message) bool {
	for i := len(msgs) - 1; i >= 0; i-- {
		if !isCompaction(msgs[i]) {
			return msgs[i].Role == RoleAssistant && len(pendingCalls(msgs[i])) == 0
		}
	}
	return false
}

func serialize(emit EventSink) EventSink {
	var mu sync.Mutex
	return func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		if emit != nil {
			emit(e)
		}
	}
}

func (cfg LoopConfig) withDefaults() LoopConfig {
	if cfg.Stream == nil {
		cfg.Stream = GoaiStream
	}
	if cfg.ConvertToLLM == nil {
		cfg.ConvertToLLM = DefaultConvertToLLM
		if cfg.ToolResultFiles {
			cfg.ConvertToLLM = ConvertWithFiles
		}
	}
	return cfg
}

// run is one run of the loop.
type run struct {
	ctx   context.Context
	c     *Context
	cfg   LoopConfig
	emit  EventSink
	added []Message // what the run added to the transcript
	turns int       // replies so far; a request that was too long is not one
}

// newRun announces a run and its first turn.
func newRun(ctx context.Context, c *Context, cfg LoopConfig, emit EventSink) *run {
	r := &run{ctx: ctx, c: c, cfg: cfg.withDefaults(), emit: serialize(emit)}
	c.Messages = identify(c.Messages)
	r.emit(Event{Type: EventAgentStart})
	r.emit(Event{Type: EventTurnStart})
	return r
}

// loop runs turns until nothing asks for another one: a turn is a reply and the results of its tool
// calls. It returns ErrMaxTurns when cfg.MaxTurns cut the run short, else nil.
func (r *run) loop() error {
	err := r.takeTurns()
	r.emit(Event{Type: EventAgentEnd, Messages: r.added})
	return err
}

func (r *run) takeTurns() error {
	retried := false                             // the last request was too long and is being retried
	pending := r.poll(r.cfg.GetSteeringMessages) // the user may have typed while the run was starting
	for {
		r.add(pending)
		r.compactIfLong()
		msg := streamAssistant(r.ctx, r.c, r.cfg, r.emit)
		r.added = append(r.added, msg)

		if msg.StopReason == StopError || msg.StopReason == StopAborted {
			turn := r.turn(msg, nil)
			finishTurn(r.ctx, r.cfg.FinishTurn, turn)
			r.emit(Event{Type: EventTurnEnd, Message: &msg})
			if retried || !r.compactOverflow(msg) {
				return nil
			}
			retried = true
			pending = r.nextTurn(turn, nil)
			continue
		}
		retried = false
		r.turns++

		results, stop := runToolCalls(r.ctx, r.c, msg, r.cfg, r.emit)
		r.c.Messages = append(r.c.Messages, results...)
		r.added = append(r.added, results...)
		turn := r.turn(msg, results)
		decision := finishTurn(r.ctx, r.cfg.FinishTurn, turn)
		r.emit(Event{Type: EventTurnEnd, Message: &msg, ToolResults: results})

		if decision == TurnEnd {
			return nil
		}
		answerTools := len(results) > 0 && !stop
		// Stop before polling, so that queued messages stay queued. An aborted run goes on to
		// record its aborted turn, as it does without a limit.
		if r.cfg.MaxTurns > 0 && r.turns >= r.cfg.MaxTurns && r.ctx.Err() == nil {
			if answerTools || decision == TurnContinue {
				return ErrMaxTurns
			}
			return nil
		}
		pending = r.poll(r.cfg.GetSteeringMessages)
		if len(pending) == 0 && !answerTools {
			// The agent would stop here.
			pending = r.poll(r.cfg.GetFollowUpMessages)
			if len(pending) == 0 && decision != TurnContinue {
				return nil
			}
		}
		pending = r.nextTurn(turn, pending)
	}
}

func (r *run) turn(msg Message, results []Message) TurnContext {
	return TurnContext{Message: msg, ToolResults: results, Context: r.c, NewMessages: r.added}
}

// nextTurn runs the PrepareNextTurn hooks and starts a turn after last. It returns the messages to
// add: those of the hooks, then the pending ones.
func (r *run) nextTurn(last TurnContext, pending []Message) []Message {
	if len(r.cfg.PrepareNextTurn) > 0 {
		u := prepareNextTurn(r.cfg.PrepareNextTurn, last)
		if u.Context != nil {
			r.c = u.Context
			r.c.Messages = identify(r.c.Messages)
		}
		if u.Model != nil {
			r.cfg.Model = u.Model
		}
		r.cfg.ThinkingLevel = cmp.Or(u.ThinkingLevel, r.cfg.ThinkingLevel)
		// Preparation can be slow: pick up steering queued meanwhile, but only poll again if the
		// earlier poll returned nothing (one-at-a-time mode).
		if len(pending) == 0 {
			pending = r.poll(r.cfg.GetSteeringMessages)
		}
		pending = slices.Concat(u.Messages, pending)
	}
	r.emit(Event{Type: EventTurnStart})
	return pending
}

// add puts messages at the end of the transcript and announces them.
func (r *run) add(msgs []Message) {
	for _, m := range msgs {
		link(&m, lastID(r.c.Messages))
		announce(m, r.emit)
		r.c.Messages = append(r.c.Messages, m)
		r.added = append(r.added, m)
	}
}

// compactIfLong makes room before a request that comes close to the context window. If it fails, the
// request may still fit: the provider decides.
func (r *run) compactIfLong() {
	if shouldCompact(r.c, r.cfg) {
		r.compact(CompactThreshold)
	}
}

// compactOverflow makes room after the provider rejected a request as too long. It reports whether
// the request is worth another try.
func (r *run) compactOverflow(failed Message) bool {
	return r.cfg.Compaction.ContextWindow > 0 && isOverflow(failed) && r.compact(CompactOverflow)
}

func (r *run) compact(reason CompactionReason) bool {
	m, err := compact(r.ctx, r.c, r.cfg, reason, "", r.emit)
	if err != nil {
		return false // compaction_end carried the error
	}
	r.added = append(r.added, m)
	return true
}

// poll takes queued messages. Once the run is aborted they stay queued: nothing would answer them.
func (r *run) poll(hooks []GetMessagesHook) []Message {
	if r.ctx.Err() != nil {
		return nil
	}
	return pollMessages(hooks)
}

func announce(m Message, emit EventSink) {
	emit(Event{Type: EventMessageStart, Message: &m})
	emit(Event{Type: EventMessageEnd, Message: &m})
}

func pollMessages(hooks []GetMessagesHook) []Message {
	var out []Message
	for _, hook := range hooks {
		if hook != nil {
			out = append(out, hook()...)
		}
	}
	return out
}

func finishTurn(ctx context.Context, hooks []FinishTurnHook, t TurnContext) TurnDecision {
	t.Decision = TurnDefault
	for _, hook := range hooks {
		if hook == nil {
			continue
		}
		switch hook(ctx, t) {
		case TurnEnd:
			t.Decision = TurnEnd
		case TurnContinue:
			if t.Decision != TurnEnd {
				t.Decision = TurnContinue
			}
		}
	}
	return t.Decision
}

// prepareNextTurn joins what the hooks return. The later one wins, and messages add up.
func prepareNextTurn(hooks []PrepareNextTurnHook, t TurnContext) TurnUpdate {
	var out TurnUpdate
	for _, hook := range hooks {
		if hook == nil {
			continue
		}
		u := hook(t)
		if u == nil {
			continue
		}
		if u.Context != nil {
			out.Context, t.Context = u.Context, u.Context
		}
		out.Messages = append(out.Messages, u.Messages...)
		if u.Model != nil {
			out.Model = u.Model
		}
		out.ThinkingLevel = cmp.Or(u.ThinkingLevel, out.ThinkingLevel)
	}
	return out
}

func streamAssistant(ctx context.Context, c *Context, cfg LoopConfig, emit EventSink) Message {
	msgs := modelView(c.Messages, c.Tools, cfg)
	for _, hook := range cfg.TransformContext {
		if hook != nil {
			msgs = hook(ctx, msgs)
		}
	}
	tools, search, msgs, err := planTools(c.Tools, answerCalls(msgs), cfg)
	if err != nil {
		final := Message{Role: RoleAssistant, StopReason: StopError, ErrorMessage: err.Error(), Err: err, Timestamp: now()}
		link(&final, lastID(c.Messages))
		c.Messages = append(c.Messages, final)
		announce(final, emit)
		return final
	}
	req := StreamRequest{
		SystemPrompt:  c.SystemPrompt,
		Messages:      cfg.ConvertToLLM(msgs),
		Tools:         tools,
		ToolSearch:    search,
		ThinkingLevel: cfg.ThinkingLevel,
		OutputSchema:  cfg.outputSchema,
		Options:       cfg.StreamOptions,
	}

	started := false
	final := cfg.Stream(ctx, cfg.Model, req, func(ev StreamEvent) {
		switch ev.Type {
		case StreamStart:
			started = true
			emit(Event{Type: EventMessageStart, Message: ev.Partial})
		case StreamDone, StreamError:
			// Final message is emitted below.
		default:
			if started {
				e := ev
				emit(Event{Type: EventMessageUpdate, Message: ev.Partial, AssistantEvent: &e})
			}
		}
	})
	if final.Timestamp == 0 {
		final.Timestamp = now()
	}
	link(&final, lastID(c.Messages))
	c.Messages = append(c.Messages, final)
	if !started {
		emit(Event{Type: EventMessageStart, Message: &final})
	}
	emit(Event{Type: EventMessageEnd, Message: &final})
	return final
}
