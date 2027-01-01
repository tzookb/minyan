package minyan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
)

// ErrNeedsApproval is returned by Prompt and the other methods that run the agent when a tool call waits
// for a person, see Tool.NeedsApproval. PendingApprovals lists the calls, and Resume goes on with the
// decisions. Until then every Prompt and Continue returns this error and changes nothing.
//
// The transcript holds all there is to know, so the decision can come in a later request or after a
// restart: save Messages, and make a new agent from them when the person has answered.
var ErrNeedsApproval = errors.New("a tool call needs approval before the run can go on")

// ErrApprovalMismatch is returned by Resume when the decisions are not exactly those for the pending
// calls, or when edited arguments don't fit the tool. No tool has run then, and the calls still wait.
var ErrApprovalMismatch = errors.New("the decisions don't match the tool calls that need approval")

// The CustomType of the messages that record an approval in the transcript. The model never sees them.
const (
	// ApprovalRequestType is for the message that says which calls wait. Its Data is an
	// ApprovalRequest, or a map with the same JSON after loading it.
	ApprovalRequestType = "approval_request"
	// ApprovalDecisionType is for the message that says what was decided, added before the tools run.
	// Its Data is an ApprovalDecision, or a map with the same JSON after loading it.
	ApprovalDecisionType = "approval_decision"
)

// ApprovalRequest is the Data of an ApprovalRequestType message.
type ApprovalRequest struct {
	// Calls have the arguments the tools will run with, after the BeforeToolCall hooks.
	Calls []ToolCall `json:"calls"`
}

// ApprovalDecision is the Data of an ApprovalDecisionType message.
type ApprovalDecision struct {
	Decisions []Decision `json:"decisions"`
}

// Decision is a person's answer about one tool call. Make it with Approve, ApproveWith or Deny.
type Decision struct {
	ToolCallID string `json:"toolCallId"`
	Approved   bool   `json:"approved"`
	// Args replace the arguments of an approved call. Empty runs it as it was shown.
	Args json.RawMessage `json:"args,omitempty"`
	// Reason tells the model why the call was denied.
	Reason string `json:"reason,omitempty"`
}

// Approve lets a tool call run with the arguments that PendingApprovals showed.
func Approve(toolCallID string) Decision { return Decision{ToolCallID: toolCallID, Approved: true} }

// ApproveWith lets a tool call run with other arguments, such as a smaller amount. The model is told. args
// is anything that encodes to the tool's JSON; it panics when args can't be encoded.
//
// The arguments are checked against the tool's schema and go through the BeforeToolCall hooks again.
func ApproveWith(toolCallID string, args any) Decision {
	b, err := json.Marshal(args)
	if err != nil {
		panic(fmt.Sprintf("minyan: arguments for ApproveWith: %v", err))
	}
	return Decision{ToolCallID: toolCallID, Approved: true, Args: b}
}

// Deny keeps a tool call from running. The model gets the reason, which can be empty, and goes on.
func Deny(toolCallID, reason string) Decision {
	return Decision{ToolCallID: toolCallID, Reason: reason}
}

// RequireApproval returns the tool with every call waiting for a person:
//
//	refund := minyan.NewTool("refund", "Refund an order", refundOrder).RequireApproval()
//
// A person's yes doesn't say that they may do it: check that in the tool, as in any request handler.
func (t Tool) RequireApproval() Tool {
	t.NeedsApproval = func(context.Context, json.RawMessage) bool { return true }
	return t
}

// RequireApprovalWhen returns the tool with the calls waiting for a person that when picks by their
// arguments, which are those of NewTool:
//
//	minyan.RequireApprovalWhen(refund, func(ctx context.Context, a RefundArgs) bool { return a.Amount > 100 })
//
// Arguments that don't decode into Args need approval.
func RequireApprovalWhen[Args any](t Tool, when func(ctx context.Context, args Args) bool) Tool {
	t.NeedsApproval = func(ctx context.Context, raw json.RawMessage) bool {
		var args Args
		return json.Unmarshal(raw, &args) != nil || when(ctx, args)
	}
	return t
}

// PendingApprovals returns the tool calls in a transcript that wait for a decision, with the arguments
// they will run with. Use it on saved messages; an Agent has a method for its own.
func PendingApprovals(msgs []Message) []ToolCall {
	settled := map[string]bool{}
	for _, m := range slices.Backward(msgs) {
		switch {
		case m.Role == RoleUser || m.Role == RoleAssistant:
			return nil
		case m.Role == RoleToolResult:
			settled[m.ToolCallID] = true
		case m.CustomType == ApprovalDecisionType:
			// Decided but without a result: the app stopped while the tool ran. Asking again could run
			// it twice, so the model is told instead, see answerCalls.
			d, _ := customData[ApprovalDecision](m)
			for _, one := range d.Decisions {
				settled[one.ToolCallID] = true
			}
		case m.CustomType == ApprovalRequestType:
			req, _ := customData[ApprovalRequest](m)
			return slices.DeleteFunc(slices.Clone(req.Calls), func(c ToolCall) bool { return settled[c.ID] })
		}
	}
	return nil
}

// customData returns the Data of a custom message, which is a map after a JSON round trip.
func customData[T any](m Message) (T, bool) {
	if d, ok := m.Data.(T); ok {
		return d, true
	}
	var d T
	b, err := json.Marshal(m.Data)
	return d, err == nil && json.Unmarshal(b, &d) == nil
}

// PendingApprovals returns the tool calls that wait for a decision, with the arguments they will run
// with. Show them to a person and pass the answers to Resume.
func (a *Agent) PendingApprovals() []ToolCall { return PendingApprovals(a.Messages()) }

// Resume goes on after ErrNeedsApproval. It takes one decision for every pending call, runs the approved
// tools, tells the model about the others and returns what Prompt would: the final reply, or
// ErrNeedsApproval again when a later call needs it.
//
//	reply, err := a.Resume(ctx, minyan.Approve(call.ID))
//
// To let the user write something else instead of deciding, queue it first and deny the calls:
//
//	a.Steer(text)
//	a.Resume(ctx, minyan.Deny(call.ID, ""))
//
// Two agents made from the same saved messages don't know of each other, and would both run the tool.
// Let only one request at a time load, resume and save a conversation.
func (a *Agent) Resume(ctx context.Context, decisions ...Decision) (Message, error) {
	return a.exclusive(ctx, resume(decisions))
}

// ResumeStream is Resume as an iterator over the events of the run, as Stream is for Prompt.
func (a *Agent) ResumeStream(ctx context.Context, decisions ...Decision) iter.Seq2[Event, error] {
	return a.stream(ctx, resume(decisions))
}

// ResumeAs is Resume for a run that PromptAs started.
func ResumeAs[T any](ctx context.Context, a *Agent, decisions ...Decision) (T, error) {
	return runAs[T](ctx, a, resume(decisions))
}

func resume(decisions []Decision) runFn {
	return func(ctx context.Context, c *Context, cfg LoopConfig, emit EventSink) error {
		_, err := RunLoopResume(ctx, decisions, c, cfg, emit)
		return err
	}
}

// RunLoopResume goes on with a run that stopped for approvals, see Agent.Resume. It returns the messages
// it added.
func RunLoopResume(ctx context.Context, decisions []Decision, c *Context, cfg LoopConfig, emit EventSink) ([]Message, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err() // the decisions are not used up
	}
	c.Messages = identify(c.Messages)
	calls := PendingApprovals(c.Messages)
	byID, err := matchDecisions(calls, decisions, c.Tools)
	if err != nil {
		return nil, err
	}
	r := newRun(ctx, c, cfg, emit)
	err = r.loop(func() (bool, error) { return r.resume(calls, byID, decisions) })
	return r.added, err
}

// matchDecisions checks that there is exactly one decision for each call, and that edited arguments fit.
func matchDecisions(calls []ToolCall, decisions []Decision, tools []Tool) (map[string]Decision, error) {
	if len(calls) == 0 {
		return nil, fmt.Errorf("%w: none is waiting", ErrApprovalMismatch)
	}
	byID := map[string]Decision{}
	for _, d := range decisions {
		i := slices.IndexFunc(calls, func(c ToolCall) bool { return c.ID == d.ToolCallID })
		if i < 0 {
			return nil, fmt.Errorf("%w: no call %q is waiting", ErrApprovalMismatch, d.ToolCallID)
		}
		if _, twice := byID[d.ToolCallID]; twice {
			return nil, fmt.Errorf("%w: two decisions for call %q", ErrApprovalMismatch, d.ToolCallID)
		}
		byID[d.ToolCallID] = d
		if tool, ok := findTool(tools, calls[i].Name); ok && d.Approved && len(d.Args) > 0 {
			if _, err := toolArgs(tool, d.Args); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrApprovalMismatch, err)
			}
		}
	}
	for _, c := range calls {
		if _, ok := byID[c.ID]; !ok {
			return nil, fmt.Errorf("%w: no decision for call %q of %s", ErrApprovalMismatch, c.ID, c.Name)
		}
	}
	return byID, nil
}

// resume finishes the turn that stopped for approvals. It reports whether the run is over.
func (r *run) resume(calls []ToolCall, byID map[string]Decision, decisions []Decision) (bool, error) {
	at := len(r.c.Messages) - 1
	for r.c.Messages[at].Role != RoleAssistant {
		at--
	}
	// Recorded before the tools run: after a crash nobody is asked again for a call that may have run.
	r.add([]Message{{Role: RoleCustom, CustomType: ApprovalDecisionType, Data: ApprovalDecision{decisions}, Timestamp: now()}})

	msg := r.c.Messages[at]
	b := &toolBatch{ctx: r.ctx, c: r.c, msg: msg, cfg: r.cfg, emit: r.emit, parent: lastID(r.c.Messages)}
	b.begin = func(tc ToolCall) (prepared, *outcome) { return b.decided(tc, byID[tc.ID]) }
	results, stop := b.runAll(calls)
	r.c.Messages = append(r.c.Messages, results...)
	r.added = append(r.added, results...)

	var all []Message // also those from before the pause
	for _, m := range r.c.Messages[at+1:] {
		if m.Role == RoleToolResult {
			all = append(all, m)
		}
	}
	return r.endTurn(msg, all, stop)
}

// decided is toolBatch.begin for a call that a person has decided on.
func (b *toolBatch) decided(tc ToolCall, d Decision) (prepared, *outcome) {
	edited := d.Approved && len(d.Args) > 0
	if edited {
		tc.Arguments = d.Args
	}
	b.started(tc)
	if !d.Approved {
		text := "This call was not approved, so it did not run."
		if d.Reason != "" {
			text += " Reason: " + d.Reason
		}
		o := failedCall(tc, text)
		return prepared{}, &o
	}
	if edited {
		p, o := b.prepare(tc) // the hooks have not seen these arguments
		p.edited = true
		return p, o
	}
	tool, ok := b.find(tc.Name)
	if !ok {
		o := failedCall(tc, fmt.Sprintf("Tool %s not found", tc.Name))
		return prepared{}, &o
	}
	if b.ctx.Err() != nil {
		o := failedCall(tc, abortedText)
		return prepared{}, &o
	}
	return prepared{call: tc, tool: tool, args: tc.Arguments}, nil
}

// needsApproval asks the tool whether a call has to wait.
func needsApproval(ctx context.Context, p prepared) (waits bool, err error) {
	defer rescue(p.tool.Name, &err)
	return p.tool.NeedsApproval(ctx, p.args), nil
}
