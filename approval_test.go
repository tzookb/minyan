package minyan

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/zendev-sh/goai/provider/anthropic"
)

type refundArgs struct {
	Order  string `json:"order"`
	Amount int    `json:"amount"`
}

// refunds is a model script with its tools: refund, which needs approval above 100, and echo.
type refunds struct {
	scripted
	ran []refundArgs
	def Definition
}

func newRefunds(replies ...Message) *refunds {
	r := &refunds{scripted: scripted{replies: replies}}
	tool := NewTool("refund", "", func(_ context.Context, a refundArgs) (string, error) {
		r.ran = append(r.ran, a)
		return "refunded " + a.Order, nil
	})
	tool = RequireApprovalWhen(tool, func(_ context.Context, a refundArgs) bool { return a.Amount > 100 })
	r.def = Define(anthropic.Chat("m")).Tools(tool, echoTool).With(func(o *Options) { o.Loop.Stream = r.fn })
	return r
}

func calls(parts ...Part) Message { return Message{Content: parts, StopReason: StopToolUse} }

func says(text string) Message { return Message{Content: Parts{textPart(text)}, StopReason: StopStop} }

func results(req StreamRequest) map[string]string {
	out := map[string]string{}
	for _, m := range req.Messages {
		for _, p := range m.Content {
			if p.Type == "tool-result" {
				out[p.ToolCallID] = p.ToolOutput
			}
		}
	}
	return out
}

var ctx = context.Background()

func TestApprovalPausesAndResumesAfterReload(t *testing.T) {
	r := newRefunds(calls(
		toolCall("big", "refund", `{"order":"a","amount":500}`),
		toolCall("small", "refund", `{"order":"b","amount":5}`),
		toolCall("say", "echo", `{"text":"hi"}`),
	), says("done"))
	a := r.def.New()
	var starts []string
	a.Subscribe(func(e Event) {
		if e.Type == EventToolStart {
			starts = append(starts, e.ToolCallID)
		}
	})
	_, err := a.Prompt(ctx, "refund")
	if !errors.Is(err, ErrNeedsApproval) || len(r.ran) != 1 || r.ran[0].Order != "b" || strings.Join(starts, ",") != "small,say" {
		t.Fatalf("err = %v, ran = %v, started = %v", err, r.ran, starts)
	}
	waiting := a.PendingApprovals()
	if len(waiting) != 1 || waiting[0].ID != "big" || string(waiting[0].Arguments) != `{"order":"a","amount":500}` {
		t.Fatalf("waiting = %+v", waiting)
	}

	b := r.def.New(reload(t, a.Messages())...)
	if got := b.PendingApprovals(); len(got) != 1 || got[0].ID != "big" {
		t.Fatalf("waiting after reload = %+v", got)
	}
	reply, err := b.Resume(ctx, Approve("big"))
	if err != nil || reply.Text() != "done" || len(r.ran) != 2 || r.ran[1] != (refundArgs{"a", 500}) {
		t.Fatalf("reply = %q, err = %v, ran = %v", reply.Text(), err, r.ran)
	}
	if got := results(r.requests[1]); len(got) != 3 || got["big"] != "refunded a" {
		t.Errorf("the model got %v", got)
	}
	if len(b.PendingApprovals()) != 0 {
		t.Error("still waiting")
	}
	if _, err := b.Resume(ctx, Approve("big")); !errors.Is(err, ErrApprovalMismatch) || len(r.ran) != 2 {
		t.Errorf("second Resume: err = %v, ran = %v", err, r.ran)
	}
}

func TestApprovalDenyAndEdit(t *testing.T) {
	r := newRefunds(calls(
		toolCall("1", "refund", `{"order":"a","amount":500}`),
		toolCall("2", "refund", `{"order":"b","amount":600}`),
	), says("ok"))
	hooked := 0
	a := r.def.BeforeToolCall(func(context.Context, ToolCallContext) *BeforeToolCallResult { hooked++; return nil }).New()
	_, _ = a.Prompt(ctx, "refund")
	if _, err := a.Resume(ctx, Deny("1", "too late"), ApproveWith("2", refundArgs{"b", 50})); err != nil {
		t.Fatal(err)
	}
	if len(r.ran) != 1 || r.ran[0].Amount != 50 || hooked != 3 {
		t.Errorf("ran = %v, hooks ran %d times", r.ran, hooked)
	}
	got := results(r.requests[1])
	if !strings.Contains(got["1"], "not approved") || !strings.Contains(got["1"], "too late") {
		t.Errorf("denied: %q", got["1"])
	}
	if !strings.Contains(got["2"], `"amount":50`) || !strings.Contains(got["2"], "refunded b") {
		t.Errorf("edited: %q", got["2"])
	}
}

func TestApprovalMismatchRunsNothing(t *testing.T) {
	r := newRefunds(calls(
		toolCall("1", "refund", `{"order":"a","amount":500}`),
		toolCall("2", "refund", `{"order":"b","amount":600}`),
	))
	a := r.def.New()
	_, _ = a.Prompt(ctx, "refund")
	before := len(a.Messages())
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for name, ds := range map[string][]Decision{
		"none":     nil,
		"missing":  {Approve("1")},
		"unknown":  {Approve("1"), Approve("2"), Approve("3")},
		"twice":    {Approve("1"), Approve("2"), Deny("1", "")},
		"bad args": {Approve("1"), ApproveWith("2", map[string]any{"amount": "lots"})},
	} {
		if _, err := a.Resume(ctx, ds...); !errors.Is(err, ErrApprovalMismatch) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := a.Resume(canceled, Approve("1"), Approve("2")); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: err = %v", err)
	}
	// Nothing else gets past the decision either.
	a.Steer("hurry")
	if a.HasQueuedMessages() {
		t.Error("an app that calls Continue while messages are queued would never stop")
	}
	if _, err := a.Prompt(ctx, "hello?"); !errors.Is(err, ErrNeedsApproval) {
		t.Errorf("Prompt: %v", err)
	}
	if _, err := a.Continue(ctx); !errors.Is(err, ErrNeedsApproval) {
		t.Errorf("Continue: %v", err)
	}
	if len(r.ran) != 0 || len(a.Messages()) != before || len(a.PendingApprovals()) != 2 || len(r.requests) != 1 {
		t.Errorf("ran = %v, %d messages instead of %d", r.ran, len(a.Messages()), before)
	}
}

// The app dies after the decision was saved, while the tool runs. Nobody may be asked again.
func TestApprovalIsNotAskedAgainAfterCrash(t *testing.T) {
	r := newRefunds(calls(toolCall("1", "refund", `{"order":"a","amount":500}`)), says("x"), says("sorry"))
	a := r.def.New()
	_, _ = a.Prompt(ctx, "refund")
	_, _ = a.Resume(ctx, Approve("1"))
	saved := reload(t, a.Messages())
	for i, m := range saved {
		if m.CustomType == ApprovalDecisionType {
			saved = saved[:i+1]
			break
		}
	}
	b := r.def.New(saved...)
	if len(b.PendingApprovals()) != 0 {
		t.Fatal("asked again")
	}
	if _, err := b.Continue(ctx); err != nil || len(r.ran) != 1 {
		t.Fatalf("err = %v, ran = %v", err, r.ran)
	}
	if got := results(r.requests[2])["1"]; !strings.Contains(got, "stopped before") {
		t.Errorf("the model got %q", got)
	}
}

func TestApprovalSteeringWaitsForResume(t *testing.T) {
	r := newRefunds(calls(toolCall("1", "refund", `{"order":"a","amount":500}`)), says("ok"))
	a := r.def.New()
	_, _ = a.Prompt(ctx, "refund")
	a.Steer("never mind")
	if _, err := a.Resume(ctx, Deny("1", "")); err != nil {
		t.Fatal(err)
	}
	sent := r.requests[1].Messages
	if last := sent[len(sent)-1].Content[0].Text; last != "never mind" {
		t.Errorf("last message = %q", last)
	}
}

// In order means that a later call can count on the earlier one.
func TestApprovalHoldsBackLaterSequentialCalls(t *testing.T) {
	r := newRefunds(calls(
		toolCall("1", "refund", `{"order":"a","amount":500}`),
		toolCall("2", "echo", `{"text":"refunded!"}`),
		toolCall("3", "refund", `{"order":"c","amount":700}`),
	), says("ok"))
	a := r.def.With(func(o *Options) { o.Loop.ToolExecution = Sequential }).New()
	_, err := a.Prompt(ctx, "refund")
	if !errors.Is(err, ErrNeedsApproval) || len(a.PendingApprovals()) != 2 {
		t.Fatalf("err = %v, waiting = %v", err, a.PendingApprovals())
	}
	if _, err := a.Resume(ctx, Approve("1"), Approve("3")); err != nil || len(r.ran) != 2 || r.ran[0].Order != "a" {
		t.Fatalf("err = %v, ran = %v", err, r.ran)
	}
	if got := results(r.requests[1])["2"]; !strings.Contains(got, "did not run") {
		t.Errorf("the model got %q", got)
	}
}

func TestApprovalPredicatePanicFailsTheCall(t *testing.T) {
	r := newRefunds(calls(toolCall("1", "echo", `{"text":"x"}`)), says("ok"))
	tool := echoTool
	tool.Name = "echo2"
	tool.NeedsApproval = func(context.Context, json.RawMessage) bool { panic("boom") }
	r.replies[0].Content[0].ToolName = "echo2"
	if _, err := r.def.Tools(tool).New().Prompt(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	if got := results(r.requests[1])["1"]; !strings.Contains(got, "panicked") {
		t.Errorf("the model got %q", got)
	}
}

func TestApprovalOfDeferredToolAndHookArgs(t *testing.T) {
	r := newRefunds(calls(toolCall("1", CallToolName, `{"name":"late","arguments":{"text":"x"}}`)), says("ok"))
	late := echoTool.RequireApproval()
	late.Name, late.Deferred = "late", true
	a := r.def.Tools(late).BeforeToolCall(func(context.Context, ToolCallContext) *BeforeToolCallResult {
		return &BeforeToolCallResult{Args: json.RawMessage(`{"text":"rewritten"}`)}
	}).New()
	_, err := a.Prompt(ctx, "x")
	waiting := a.PendingApprovals()
	if !errors.Is(err, ErrNeedsApproval) || len(waiting) != 1 || waiting[0].Name != "late" || string(waiting[0].Arguments) != `{"text":"rewritten"}` {
		t.Fatalf("err = %v, waiting = %+v", err, waiting)
	}
	if _, err := a.Resume(ctx, Approve("1")); err != nil {
		t.Fatal(err)
	}
	if got := results(r.requests[1])["1"]; got != "echo:rewritten" {
		t.Errorf("the model got %q", got)
	}
}

func TestResumeStreamAndResumeAs(t *testing.T) {
	r := newRefunds(calls(toolCall("1", "refund", `{"order":"a","amount":500}`)), says("streamed"))
	a := r.def.New()
	for _, err := range a.Stream(ctx, "x") {
		if err != nil && !errors.Is(err, ErrNeedsApproval) {
			t.Fatal(err)
		}
	}
	text, types := "", []Event{}
	for e, err := range a.ResumeStream(ctx, Approve("1")) {
		if err != nil {
			t.Fatal(err)
		}
		text += e.TextDelta()
		types = append(types, e)
	}
	if got := eventTypes(types); text != "streamed" || !strings.HasPrefix(got, "agent_start,turn_start,message_start,message_end,tool_execution_start,tool_execution_end") || !strings.HasSuffix(got, "turn_end,agent_end") {
		t.Errorf("text = %q, events = %s", text, got)
	}

	r = newRefunds(calls(toolCall("1", "refund", `{"order":"a","amount":500}`)), says(`{"order":"a","amount":1}`))
	a = r.def.New()
	if _, err := PromptAs[refundArgs](ctx, a, "x"); !errors.Is(err, ErrNeedsApproval) {
		t.Fatal(err)
	}
	out, err := ResumeAs[refundArgs](ctx, a, Approve("1"))
	if err != nil || out.Amount != 1 || len(r.requests[1].OutputSchema) == 0 {
		t.Errorf("out = %+v, err = %v", out, err)
	}
}

func TestApprovalFinishTurnSeesTheWholeTurn(t *testing.T) {
	r := newRefunds(calls(
		toolCall("1", "refund", `{"order":"a","amount":500}`), toolCall("2", "echo", `{"text":"x"}`)), says("ok"))
	var seen []int
	a := r.def.With(func(o *Options) {
		o.Loop.FinishTurn = []FinishTurnHook{func(_ context.Context, t TurnContext) TurnDecision {
			seen = append(seen, len(t.ToolResults))
			return TurnDefault
		}}
	}).New()
	_, _ = a.Prompt(ctx, "x")
	if len(seen) != 0 {
		t.Error("the turn is not finished yet")
	}
	_, _ = a.Resume(ctx, Approve("1"))
	if len(seen) != 2 || seen[0] != 2 {
		t.Errorf("seen = %v", seen)
	}
}
