package minyan

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// toolBatch runs the tool calls of one reply.
type toolBatch struct {
	ctx    context.Context
	c      *Context
	msg    Message // the reply
	cfg    LoopConfig
	emit   EventSink
	parent string // the message the next result follows
	// begin announces a call and gets it ready. An outcome means that it doesn't run now.
	begin   func(ToolCall) (prepared, *outcome)
	waiting []ToolCall // calls that need approval, with their final arguments
}

// outcome is a tool call with its result.
type outcome struct {
	call       ToolCall
	result     ToolResult
	durationMs *int64 // nil when the tool never ran
	waits      bool   // it needs approval, so there is no result yet
}

// prepared is a tool call that is ready to run.
type prepared struct {
	call ToolCall
	tool Tool
	args json.RawMessage
	// edited says that a person changed the arguments the model wrote.
	edited bool
}

// runToolCalls runs the tool calls of msg and returns their results in the order of the calls. stop
// reports that every result asked to end the run. waiting are the calls that need approval: they did not
// run and have no result.
func runToolCalls(ctx context.Context, c *Context, msg Message, cfg LoopConfig, emit EventSink) (results []Message, stop bool, waiting []ToolCall) {
	calls := msg.ToolCalls()
	if len(calls) == 0 {
		return nil, false, nil
	}
	b := &toolBatch{ctx: ctx, c: c, msg: msg, cfg: cfg, emit: emit, parent: msg.ID}
	b.begin = b.announce
	if msg.StopReason == StopLength {
		// Output hit the token limit: every call may carry truncated arguments.
		return b.rejectTruncated(calls), false, nil
	}
	for i, tc := range calls {
		calls[i] = unwrapCall(tc, c.Tools)
	}
	results, stop = b.runAll(calls)
	return results, stop, b.waiting
}

// runAll runs calls and publishes their results.
func (b *toolBatch) runAll(calls []ToolCall) (results []Message, stop bool) {
	var done []outcome
	if b.sequential(calls) {
		done, results = b.runInOrder(calls)
	} else {
		done, results = b.runParallel(calls)
	}
	return results, !slices.ContainsFunc(done, func(o outcome) bool { return !o.result.Terminate })
}

func (b *toolBatch) sequential(calls []ToolCall) bool {
	return b.cfg.ToolExecution == Sequential || slices.ContainsFunc(calls, func(tc ToolCall) bool {
		t, _ := findTool(b.c.Tools, tc.Name)
		return t.ExecutionMode == Sequential
	})
}

func (b *toolBatch) rejectTruncated(calls []ToolCall) []Message {
	var out []Message
	for _, tc := range calls {
		b.started(tc)
		o := failedCall(tc, fmt.Sprintf(
			"Tool call %q was not executed: the response hit the output token limit, so its arguments may be truncated. Re-issue the tool call with complete arguments.", tc.Name))
		b.ended(o)
		out = append(out, b.publish(o))
	}
	return out
}

func (b *toolBatch) runInOrder(calls []ToolCall) ([]outcome, []Message) {
	var done []outcome
	var msgs []Message
	for _, tc := range calls {
		p, o := b.begin(tc)
		if o == nil && len(b.waiting) > 0 {
			// It may rely on the calls before it, and those have not run.
			late := failedCall(tc, "This call did not run: a call before it waits for approval. Call it again if it is still needed.")
			o = &late
		}
		if o == nil {
			o = b.run(p)
		}
		done = append(done, *o)
		if o.waits {
			continue
		}
		b.ended(*o)
		msgs = append(msgs, b.publish(*o))
	}
	return done, msgs
}

// runParallel prepares the calls one by one, so that hooks see them in order, and runs them
// concurrently. tool_execution_end events come as tools finish, result messages in source order.
func (b *toolBatch) runParallel(calls []ToolCall) ([]outcome, []Message) {
	done := make([]outcome, len(calls))
	var wg sync.WaitGroup
	// A panic in a hook or subscriber must reach the caller of Prompt, as in sequential mode. Left
	// on a tool's goroutine it would end the process, out of reach of any recover in the app.
	var panicOnce sync.Once
	var panicked any

	ctx, cancel := context.WithCancel(b.ctx)
	allStarted := false
	defer func() {
		// A panic while preparing a call: the tools already running must not outlive the run.
		if !allStarted {
			cancel()
			wg.Wait()
		}
	}()
	running := *b
	running.ctx = ctx
	for i, tc := range calls {
		p, o := b.begin(tc)
		if o != nil {
			if !o.waits {
				b.ended(*o)
			}
			done[i] = *o
			continue
		}
		wg.Go(func() {
			defer func() {
				if r := recover(); r != nil {
					panicOnce.Do(func() { panicked = r })
				}
			}()
			o := failedCall(p.call, abortedText)
			if ctx.Err() == nil {
				o = *running.run(p)
			}
			b.ended(o)
			done[i] = o
		})
	}
	allStarted = true
	wg.Wait()
	if panicked != nil {
		panic(panicked)
	}
	msgs := make([]Message, 0, len(done))
	for _, o := range done {
		if !o.waits {
			msgs = append(msgs, b.publish(o))
		}
	}
	return done, msgs
}

// announce is toolBatch.begin for the calls of a new reply. A call that has to wait for approval is not
// announced: it starts when it is approved.
func (b *toolBatch) announce(tc ToolCall) (prepared, *outcome) {
	if tool, _ := b.find(tc.Name); tool.NeedsApproval == nil {
		b.started(tc)
		return b.prepare(tc)
	}
	p, o := b.prepare(tc)
	if o == nil {
		waits, err := needsApproval(b.ctx, p)
		if waits {
			b.waiting = append(b.waiting, ToolCall{ID: tc.ID, Name: tc.Name, Arguments: p.args})
			return p, &outcome{call: tc, waits: true}
		}
		if err != nil {
			failed := failedCall(tc, err.Error())
			o = &failed
		}
	}
	b.started(tc)
	return p, o
}

// prepare finds the tool of a call, checks its arguments and asks the BeforeToolCall hooks. When the
// call can't run it returns the outcome that says why.
func (b *toolBatch) prepare(tc ToolCall) (prepared, *outcome) {
	fail := func(text string) (prepared, *outcome) {
		o := failedCall(tc, text)
		return prepared{}, &o
	}
	if b.ctx.Err() != nil {
		return fail(abortedText)
	}
	tool, ok := b.find(tc.Name)
	if !ok {
		return fail(fmt.Sprintf("Tool %s not found", tc.Name))
	}
	args, err := toolArgs(tool, tc.Arguments)
	if err != nil {
		return fail(err.Error())
	}
	for _, hook := range b.cfg.BeforeToolCall {
		if hook == nil {
			continue
		}
		r := hook(b.ctx, ToolCallContext{AssistantMessage: b.msg, ToolCall: tc, Args: args, Context: b.c})
		if b.ctx.Err() != nil {
			return fail(abortedText)
		}
		if r == nil {
			continue
		}
		if r.Block {
			_, o := fail(cmp.Or(r.Reason, "Tool execution was blocked"))
			o.result.Terminate = r.Terminate
			return prepared{}, o
		}
		if r.Args != nil {
			args = r.Args
		}
	}
	return prepared{call: tc, tool: tool, args: args}, nil
}

// find returns the tool with that name, which can be one the loop adds for deferred tools.
func (b *toolBatch) find(name string) (Tool, bool) {
	if tool, ok := findTool(b.c.Tools, name); ok {
		return tool, true
	}
	if deferred := deferredTools(b.c.Tools); len(deferred) > 0 {
		switch name {
		case ToolSearchName:
			return newToolSearch(deferred, b.cfg.SearchTools, b.cfg.DeferredLoading == LoadInToolList), true
		case CallToolName:
			return newCallTool(), true
		}
	}
	return Tool{}, false
}

// toolArgs returns the arguments to run tool with, checked against its schema. The model reads the
// error.
func toolArgs(tool Tool, args json.RawMessage) (_ json.RawMessage, err error) {
	defer rescue(tool.Name, &err)
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if tool.PrepareArguments != nil {
		args = tool.PrepareArguments(args)
	}
	if err := ValidateArgs(tool.Parameters, args); err != nil {
		text := fmt.Sprintf("Validation failed for tool %q:\n%s\n\nReceived arguments:\n%s", tool.Name, err, args)
		if tool.Deferred {
			// The model may be calling it without having seen its definition.
			text += "\n\nParameters schema:\n" + string(tool.Parameters)
		}
		return nil, errors.New(text)
	}
	return args, nil
}

// run executes a call and passes its result through the AfterToolCall hooks.
func (b *toolBatch) run(p prepared) *outcome {
	start := time.Now()
	res, err := b.execute(p)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		res = errorResult(err.Error())
	}
	res = b.after(p, res)
	if p.edited { // else the model takes the result for that of its own arguments
		res.Content = slices.Concat(Parts{Text("The user approved this call with other arguments: " + string(p.args))}, res.Content)
	}
	return &outcome{call: p.call, result: res, durationMs: &ms}
}

// execute calls the tool through LoopConfig.WrapToolCall. A panic becomes an error.
func (b *toolBatch) execute(p prepared) (_ ToolResult, err error) {
	if p.tool.Execute == nil {
		return ToolResult{}, fmt.Errorf("tool %s has no Execute function", p.tool.Name)
	}
	var mu sync.Mutex
	accepting := true
	defer func() {
		mu.Lock()
		accepting = false
		mu.Unlock()
	}()
	onUpdate := func(r ToolResult) {
		mu.Lock()
		defer mu.Unlock()
		if accepting {
			b.emit(Event{Type: EventToolUpdate, ToolCallID: p.call.ID, ToolName: p.call.Name, Args: p.call.Arguments, PartialResult: &r})
		}
	}

	defer rescue(p.tool.Name, &err) // a panic in a wrapper
	run := func(ctx context.Context, call ToolCall, onUpdate func(ToolResult)) (_ ToolResult, err error) {
		defer rescue(p.tool.Name, &err) // a panic in the tool, which wrappers see as an error
		return p.tool.Execute(ctx, call.ID, call.Arguments, onUpdate)
	}
	if b.cfg.WrapToolCall != nil {
		run = b.cfg.WrapToolCall(run)
	}
	call := p.call
	call.Arguments = p.args
	return run(b.ctx, call, onUpdate)
}

// rescue turns a panic into err. Defer it directly.
func rescue(tool string, err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("tool %s panicked: %v", tool, r)
	}
}

func (b *toolBatch) after(p prepared, res ToolResult) ToolResult {
	for _, hook := range b.cfg.AfterToolCall {
		if hook == nil {
			continue
		}
		r := hook(b.ctx, ToolCallContext{AssistantMessage: b.msg, ToolCall: p.call, Args: p.args, Context: b.c, Result: res, IsError: res.IsError})
		if r == nil {
			continue
		}
		if r.Content != nil {
			res.Content = r.Content
		}
		if r.Details != nil {
			res.Details = r.Details
		}
		if r.Terminate != nil {
			res.Terminate = *r.Terminate
		}
		if r.IsError != nil {
			res.IsError = *r.IsError
		}
	}
	return res
}

func (b *toolBatch) started(tc ToolCall) {
	b.emit(Event{Type: EventToolStart, ToolCallID: tc.ID, ToolName: tc.Name, Args: tc.Arguments})
}

func (b *toolBatch) ended(o outcome) {
	b.emit(Event{Type: EventToolEnd, ToolCallID: o.call.ID, ToolName: o.call.Name, Result: &o.result, IsError: o.result.IsError, DurationMs: o.durationMs})
}

// publish announces the result message of a call and returns it.
func (b *toolBatch) publish(o outcome) Message {
	content := o.result.Content
	if content == nil {
		content = Parts{}
	}
	m := Message{
		ID:         newID(),
		ParentID:   b.parent,
		Role:       RoleToolResult,
		ToolCallID: o.call.ID,
		ToolName:   o.call.Name,
		Content:    content,
		Details:    o.result.Details,
		IsError:    o.result.IsError,
		DurationMs: o.durationMs,
		Timestamp:  now(),
	}
	b.parent = m.ID // each result follows the one before it
	announce(m, b.emit)
	return m
}

const abortedText = "Operation aborted"

func failedCall(tc ToolCall, text string) outcome {
	return outcome{call: tc, result: errorResult(text)}
}

func errorResult(text string) ToolResult {
	return ToolResult{Content: Parts{Text(text)}, IsError: true}
}

func findTool(tools []Tool, name string) (Tool, bool) {
	for _, t := range tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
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
