package minyan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/zendev-sh/goai/provider"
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
	emit = serialize(emit)
	c.Messages = identify(c.Messages)
	prompts = LinkMessages(c.Messages, prompts...)
	newMessages := append([]Message(nil), prompts...)
	c.Messages = append(c.Messages, prompts...)

	emit(Event{Type: EventAgentStart})
	emit(Event{Type: EventTurnStart})
	for i := range prompts {
		m := prompts[i]
		emit(Event{Type: EventMessageStart, Message: &m})
		emit(Event{Type: EventMessageEnd, Message: &m})
	}
	err := runLoop(ctx, c, &newMessages, cfg, emit)
	return newMessages, err
}

// RunLoopContinue continues from the current context without a new message.
// The last message must not be an assistant message, unless its tool calls were never answered.
// With ErrMaxTurns it also returns the messages added so far.
func RunLoopContinue(ctx context.Context, c *Context, cfg LoopConfig, emit EventSink) ([]Message, error) {
	if len(c.Messages) == 0 {
		return nil, errors.New("cannot continue: no messages in context")
	}
	if endsWithReply(c.Messages) {
		return nil, errors.New("cannot continue from message role: assistant")
	}
	emit = serialize(emit)
	c.Messages = identify(c.Messages)
	var newMessages []Message
	emit(Event{Type: EventAgentStart})
	emit(Event{Type: EventTurnStart})
	err := runLoop(ctx, c, &newMessages, cfg, emit)
	return newMessages, err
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

// pendingCalls returns the tool calls of m that need a result. Those of a failed turn are never
// sent again.
func pendingCalls(m Message) []ToolCall {
	if m.Role != RoleAssistant || m.StopReason == StopError || m.StopReason == StopAborted {
		return nil
	}
	return m.ToolCalls()
}

// answerCalls returns msgs with a failed result for every tool call that has none, which happens
// when the process died while a tool ran. Vendors reject a request with unanswered calls. Only the
// request gets these results, not the transcript. msgs is not modified.
func answerCalls(msgs []Message) []Message {
	var out []Message // nil until something is missing
	for i := 0; i < len(msgs); {
		calls := pendingCalls(msgs[i])
		// The results of a turn come before the next user or assistant message.
		end := i + 1
		answered := map[string]bool{}
		for ; end < len(msgs) && msgs[end].Role != RoleUser && msgs[end].Role != RoleAssistant; end++ {
			if msgs[end].Role == RoleToolResult {
				answered[msgs[end].ToolCallID] = true
			}
		}
		calls = slices.DeleteFunc(calls, func(tc ToolCall) bool { return answered[tc.ID] })
		if len(calls) > 0 && out == nil {
			out = slices.Clone(msgs[:i])
		}
		if out != nil {
			out = append(out, msgs[i:end]...)
		}
		for _, tc := range calls {
			r := errorResult("The app stopped before this tool finished. It may have done some or all of its work.")
			out = append(out, Message{Role: RoleToolResult, ToolCallID: tc.ID, ToolName: tc.Name,
				Content: r.Content, IsError: true, Timestamp: msgs[i].Timestamp})
		}
		i = end
	}
	if out == nil {
		return msgs
	}
	return out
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

// runLoop returns ErrMaxTurns when cfg.MaxTurns cut the run short, else nil.
func runLoop(ctx context.Context, c *Context, newMessages *[]Message, cfg LoopConfig, emit EventSink) error {
	cfg = cfg.withDefaults()
	// Once the run is aborted, queued messages stay queued: nothing would answer them here.
	poll := func(hooks []GetMessagesHook) []Message {
		if ctx.Err() != nil {
			return nil
		}
		return pollMessages(hooks)
	}
	steering := func() []Message { return poll(cfg.GetSteeringMessages) }

	var lastTurn *TurnContext
	explicitContinuation := false
	recovered := false // the last request was too long and is being retried
	turns := 0         // replies so far; a request that was too long is not one
	// The user may have typed while the run was starting.
	pending := steering()

	for {
		hasMoreToolCalls := true

		for hasMoreToolCalls || len(pending) > 0 {
			var prepared []Message
			if lastTurn != nil {
				if len(cfg.PrepareNextTurn) > 0 {
					if u := prepareNextTurn(cfg.PrepareNextTurn, *lastTurn); u != nil {
						if u.Context != nil {
							c = u.Context
							c.Messages = identify(c.Messages)
						}
						prepared = u.Messages
						if u.Model != nil {
							cfg.Model = u.Model
						}
						if u.ThinkingLevel != "" {
							cfg.ThinkingLevel = u.ThinkingLevel
						}
					}
					// Preparation can be slow: pick up steering queued meanwhile, but only
					// poll again if the earlier poll returned nothing (one-at-a-time mode).
					if len(pending) == 0 {
						pending = steering()
					}
				}
				emit(Event{Type: EventTurnStart})
			}

			for _, m := range append(prepared, pending...) {
				m := m
				link(&m, lastID(c.Messages))
				emit(Event{Type: EventMessageStart, Message: &m})
				emit(Event{Type: EventMessageEnd, Message: &m})
				c.Messages = append(c.Messages, m)
				*newMessages = append(*newMessages, m)
			}
			pending = nil

			if shouldCompact(c, cfg) {
				// If it fails, the request may still fit: go on and let the provider decide.
				if m, err := compact(ctx, c, cfg, CompactThreshold, "", emit); err == nil {
					*newMessages = append(*newMessages, m)
				}
			}
			msg := streamAssistant(ctx, c, cfg, emit)
			*newMessages = append(*newMessages, msg)

			if msg.StopReason == StopError || msg.StopReason == StopAborted {
				t := TurnContext{Message: msg, Context: c, NewMessages: *newMessages}
				finishTurn(ctx, cfg.FinishTurn, t)
				emit(Event{Type: EventTurnEnd, Message: &msg})
				if cfg.Compaction.ContextWindow > 0 && !recovered && isOverflow(msg) {
					if m, err := compact(ctx, c, cfg, CompactOverflow, "", emit); err == nil {
						*newMessages = append(*newMessages, m)
						lastTurn = &t
						recovered, hasMoreToolCalls = true, true
						continue
					}
				}
				emit(Event{Type: EventAgentEnd, Messages: *newMessages})
				return nil
			}

			recovered = false
			turns++
			calls := msg.ToolCalls()
			var results []Message
			hasMoreToolCalls = false
			if len(calls) > 0 {
				var terminate bool
				if msg.StopReason == StopLength {
					// Output hit the token limit: every call may carry truncated arguments.
					results = failTruncated(msg.ID, calls, emit)
				} else {
					results, terminate = executeToolCalls(ctx, c, msg, calls, cfg, emit)
				}
				hasMoreToolCalls = !terminate
				c.Messages = append(c.Messages, results...)
				*newMessages = append(*newMessages, results...)
			}

			lastTurn = &TurnContext{Message: msg, ToolResults: results, Context: c, NewMessages: *newMessages}
			decision := finishTurn(ctx, cfg.FinishTurn, *lastTurn)
			emit(Event{Type: EventTurnEnd, Message: &msg, ToolResults: results})

			if decision == TurnEnd {
				emit(Event{Type: EventAgentEnd, Messages: *newMessages})
				return nil
			}
			explicitContinuation = decision == TurnContinue
			// Stop before polling, so that queued messages stay queued. An aborted run goes on to
			// record its aborted turn, as it does without a limit.
			if cfg.MaxTurns > 0 && turns >= cfg.MaxTurns && ctx.Err() == nil {
				emit(Event{Type: EventAgentEnd, Messages: *newMessages})
				if hasMoreToolCalls || explicitContinuation {
					return ErrMaxTurns
				}
				return nil
			}
			pending = steering()
			if hasMoreToolCalls || len(pending) > 0 {
				explicitContinuation = false
			}
		}

		// The agent would stop here. Follow-ups restart the inner loop.
		if f := poll(cfg.GetFollowUpMessages); len(f) > 0 {
			explicitContinuation = false
			pending = f
			continue
		}
		if explicitContinuation {
			explicitContinuation = false
			continue
		}
		break
	}
	emit(Event{Type: EventAgentEnd, Messages: *newMessages})
	return nil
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

func prepareNextTurn(hooks []PrepareNextTurnHook, t TurnContext) *TurnUpdate {
	var out *TurnUpdate
	for _, hook := range hooks {
		if hook == nil {
			continue
		}
		u := hook(t)
		if u == nil {
			continue
		}
		if out == nil {
			out = &TurnUpdate{}
		}
		if u.Context != nil {
			out.Context, t.Context = u.Context, u.Context
		}
		out.Messages = append(out.Messages, u.Messages...)
		if u.Model != nil {
			out.Model = u.Model
		}
		if u.ThinkingLevel != "" {
			out.ThinkingLevel = u.ThinkingLevel
		}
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
		emit(Event{Type: EventMessageStart, Message: &final})
		emit(Event{Type: EventMessageEnd, Message: &final})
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

func failTruncated(parent string, calls []ToolCall, emit EventSink) []Message {
	var out []Message
	for _, tc := range calls {
		emit(Event{Type: EventToolStart, ToolCallID: tc.ID, ToolName: tc.Name, Args: tc.Arguments})
		f := outcome{call: tc, result: errorResult(fmt.Sprintf(
			"Tool call %q was not executed: the response hit the output token limit, so its arguments may be truncated. Re-issue the tool call with complete arguments.", tc.Name)), isError: true}
		emitEnd(f, emit)
		m := resultMessage(f, parent)
		parent = m.ID
		emitResultMessage(m, emit)
		out = append(out, m)
	}
	return out
}

type outcome struct {
	call       ToolCall
	result     ToolResult
	isError    bool
	durationMs *int64
}

type prepared struct {
	call ToolCall
	tool Tool
	args json.RawMessage
}

func executeToolCalls(ctx context.Context, c *Context, msg Message, calls []ToolCall, cfg LoopConfig, emit EventSink) ([]Message, bool) {
	calls = slices.Clone(calls)
	for i, tc := range calls {
		calls[i] = unwrapCall(tc, c.Tools)
	}
	parent := msg.ID // each result follows the one before it
	sequential := cfg.ToolExecution == Sequential
	for _, tc := range calls {
		if t, ok := findTool(c.Tools, tc.Name); ok && t.ExecutionMode == Sequential {
			sequential = true
		}
	}

	if sequential {
		var finals []outcome
		var msgs []Message
		for _, tc := range calls {
			emit(Event{Type: EventToolStart, ToolCallID: tc.ID, ToolName: tc.Name, Args: tc.Arguments})
			p, imm := prepareCall(ctx, c, msg, tc, cfg)
			var f outcome
			if imm != nil {
				f = *imm
			} else {
				f = finalize(ctx, c, msg, p, execute(ctx, p, cfg, emit), cfg)
			}
			emitEnd(f, emit)
			m := resultMessage(f, parent)
			parent = m.ID
			emitResultMessage(m, emit)
			finals = append(finals, f)
			msgs = append(msgs, m)
		}
		return msgs, shouldTerminate(finals)
	}

	// Parallel: prepare sequentially (hooks see calls in order), execute concurrently, emit
	// tool_execution_end in completion order and result messages in source order.
	finals := make([]outcome, len(calls))
	var wg sync.WaitGroup
	// A panic in a hook or subscriber must reach the caller of Prompt, as in sequential mode. Left
	// on a tool's goroutine it would end the process, out of reach of any recover in the app.
	var panicOnce sync.Once
	var panicked any
	for i, tc := range calls {
		emit(Event{Type: EventToolStart, ToolCallID: tc.ID, ToolName: tc.Name, Args: tc.Arguments})
		p, imm := prepareCall(ctx, c, msg, tc, cfg)
		if imm != nil {
			emitEnd(*imm, emit)
			finals[i] = *imm
			continue
		}
		wg.Add(1)
		go func(i int, p prepared) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					panicOnce.Do(func() { panicked = r })
				}
			}()
			var f outcome
			if ctx.Err() != nil {
				f = outcome{call: p.call, result: errorResult("Operation aborted"), isError: true}
			} else {
				f = finalize(ctx, c, msg, p, execute(ctx, p, cfg, emit), cfg)
			}
			emitEnd(f, emit)
			finals[i] = f
		}(i, p)
	}
	wg.Wait()
	if panicked != nil {
		panic(panicked)
	}
	msgs := make([]Message, 0, len(finals))
	for _, f := range finals {
		m := resultMessage(f, parent)
		parent = m.ID
		emitResultMessage(m, emit)
		msgs = append(msgs, m)
	}
	return msgs, shouldTerminate(finals)
}

func shouldTerminate(fs []outcome) bool {
	if len(fs) == 0 {
		return false
	}
	for _, f := range fs {
		if !f.result.Terminate {
			return false
		}
	}
	return true
}

func findTool(tools []Tool, name string) (Tool, bool) {
	for _, t := range tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

func prepareCall(ctx context.Context, c *Context, msg Message, tc ToolCall, cfg LoopConfig) (prepared, *outcome) {
	imm := func(text string) *outcome {
		return &outcome{call: tc, result: errorResult(text), isError: true}
	}
	if ctx.Err() != nil {
		return prepared{}, imm("Operation aborted")
	}
	tool, ok := findTool(c.Tools, tc.Name)
	if deferred := deferredTools(c.Tools); !ok && len(deferred) > 0 {
		switch tc.Name {
		case ToolSearchName:
			tool, ok = newToolSearch(deferred, cfg.SearchTools, cfg.DeferredLoading == LoadInToolList), true
		case CallToolName:
			tool, ok = newCallTool(), true
		}
	}
	if !ok {
		return prepared{}, imm(fmt.Sprintf("Tool %s not found", tc.Name))
	}
	args := tc.Arguments
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if tool.PrepareArguments != nil {
		args = tool.PrepareArguments(args)
	}
	if err := ValidateArgs(tool.Parameters, args); err != nil {
		text := fmt.Sprintf("Validation failed for tool %q:\n%s\n\nReceived arguments:\n%s", tool.Name, err, string(args))
		if tool.Deferred {
			// The model may be calling it without having seen its definition.
			text += "\n\nParameters schema:\n" + string(tool.Parameters)
		}
		return prepared{}, imm(text)
	}
	for _, hook := range cfg.BeforeToolCall {
		if hook == nil {
			continue
		}
		r := hook(ctx, ToolCallContext{AssistantMessage: msg, ToolCall: tc, Args: args, Context: c})
		if ctx.Err() != nil {
			return prepared{}, imm("Operation aborted")
		}
		if r != nil && r.Block {
			reason := r.Reason
			if reason == "" {
				reason = "Tool execution was blocked"
			}
			o := imm(reason)
			o.result.Terminate = r.Terminate
			return prepared{}, o
		}
		if r != nil && r.Args != nil {
			args = r.Args
		}
	}
	return prepared{call: tc, tool: tool, args: args}, nil
}

func execute(ctx context.Context, p prepared, cfg LoopConfig, emit EventSink) outcome {
	var mu sync.Mutex
	accepting := true
	onUpdate := func(r ToolResult) {
		mu.Lock()
		defer mu.Unlock()
		if !accepting {
			return
		}
		rr := r
		emit(Event{Type: EventToolUpdate, ToolCallID: p.call.ID, ToolName: p.call.Name, Args: p.call.Arguments, PartialResult: &rr})
	}
	start := time.Now()
	res, err := safeExecute(ctx, p, cfg.WrapToolCall, onUpdate)
	d := time.Since(start).Milliseconds()
	mu.Lock()
	accepting = false
	mu.Unlock()
	if err != nil {
		return outcome{call: p.call, result: errorResult(err.Error()), isError: true, durationMs: &d}
	}
	return outcome{call: p.call, result: res, isError: res.IsError, durationMs: &d}
}

func safeExecute(ctx context.Context, p prepared, wrap func(ToolCallFn) ToolCallFn, onUpdate func(ToolResult)) (res ToolResult, err error) {
	rescue := func(err *error) {
		if r := recover(); r != nil {
			*err = fmt.Errorf("tool %s panicked: %v", p.tool.Name, r)
		}
	}
	defer rescue(&err) // a panic in a wrapper
	run := func(ctx context.Context, call ToolCall, onUpdate func(ToolResult)) (res ToolResult, err error) {
		defer rescue(&err) // a panic in the tool, which wrappers see as an error
		return p.tool.Execute(ctx, call.ID, call.Arguments, onUpdate)
	}
	if wrap != nil {
		run = wrap(run)
	}
	call := p.call
	call.Arguments = p.args
	return run(ctx, call, onUpdate)
}

func finalize(ctx context.Context, c *Context, msg Message, p prepared, ex outcome, cfg LoopConfig) outcome {
	for _, hook := range cfg.AfterToolCall {
		if hook == nil {
			continue
		}
		r := hook(ctx, ToolCallContext{AssistantMessage: msg, ToolCall: p.call, Args: p.args, Context: c, Result: ex.result, IsError: ex.isError})
		if r == nil {
			continue
		}
		if r.Content != nil {
			ex.result.Content = r.Content
		}
		if r.Details != nil {
			ex.result.Details = r.Details
		}
		if r.Terminate != nil {
			ex.result.Terminate = *r.Terminate
		}
		if r.IsError != nil {
			ex.isError = *r.IsError
		}
	}
	return ex
}

func errorResult(text string) ToolResult {
	return ToolResult{Content: []Part{{Type: provider.PartText, Text: text}}, IsError: true}
}

func emitEnd(f outcome, emit EventSink) {
	r := f.result
	emit(Event{Type: EventToolEnd, ToolCallID: f.call.ID, ToolName: f.call.Name, Result: &r, IsError: f.isError, DurationMs: f.durationMs})
}

func resultMessage(f outcome, parent string) Message {
	content := f.result.Content
	if content == nil {
		content = []Part{}
	}
	return Message{
		ID:         newID(),
		ParentID:   parent,
		Role:       RoleToolResult,
		ToolCallID: f.call.ID,
		ToolName:   f.call.Name,
		Content:    content,
		Details:    f.result.Details,
		IsError:    f.isError,
		DurationMs: f.durationMs,
		Timestamp:  now(),
	}
}

func emitResultMessage(m Message, emit EventSink) {
	emit(Event{Type: EventMessageStart, Message: &m})
	emit(Event{Type: EventMessageEnd, Message: &m})
}
