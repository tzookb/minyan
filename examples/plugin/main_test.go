package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
)

func call(name, args string) minyan.Message {
	m := minyan.Assistant("", provider.Part{Type: provider.PartToolCall, ToolCallID: name, ToolName: name, ToolInput: json.RawMessage(args)})
	m.StopReason = minyan.StopToolUse
	return m
}

// newAgent returns an agent whose model gives these replies, 10 tokens in and 5 out each.
func newAgent(plugins []minyan.Plugin, replies ...minyan.Message) *minyan.Agent {
	return minyan.New(minyan.Options{Model: anthropic.Chat("fake"), Tools: []minyan.Tool{sendEmail}, Plugins: plugins, Loop: minyan.LoopConfig{
		Stream: func(_ context.Context, _ provider.LanguageModel, _ minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
			m := replies[0]
			replies = replies[1:]
			m.Usage = provider.Usage{InputTokens: 10, OutputTokens: 5}
			on(minyan.StreamEvent{Type: "start", Partial: &m})
			on(minyan.StreamEvent{Type: "text_delta", Delta: m.Text(), Partial: &m})
			return m
		}}})
}

func TestTodoList(t *testing.T) {
	a := newAgent([]minyan.Plugin{TodoList()},
		call("todo_add", `{"items":["one","two"]}`),
		minyan.Assistant("stops early"), // reminded of both
		call("todo_done", `{"item":"one"}`),
		minyan.Assistant("stops again"), // reminded of the one that is left
		minyan.Assistant("gives up"),    // nothing changed: the run ends
	)
	if _, err := a.Prompt(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	var reminders []string
	for _, m := range a.Messages()[1:] {
		if m.Role == minyan.RoleUser {
			reminders = append(reminders, strings.TrimPrefix(m.Text(), "These items are still open:\n"))
		}
	}
	if len(reminders) != 2 || reminders[0] != "- one\n- two" || reminders[1] != "- two" {
		t.Fatalf("reminders %q", reminders)
	}
}

func TestApproval(t *testing.T) {
	const args = `{"to":"sam","body":"hi"}`
	for _, allow := range []bool{true, false} {
		asked := ""
		ask := func(_ context.Context, c minyan.ToolCall) bool { asked += c.Name + string(c.Arguments); return allow }
		a := newAgent([]minyan.Plugin{TodoList(), Approval(ask, "send_email")},
			call("todo_add", `{"items":[]}`), call("send_email", args), minyan.Assistant("ok"))
		if _, err := a.Prompt(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		result := a.Messages()[4]
		if asked != "send_email"+args || result.IsError == allow || allow != (result.Text() == "Sent to sam") {
			t.Fatalf("allow=%v: asked %q, result %+v", allow, asked, result)
		}
	}
}

func TestBudget(t *testing.T) {
	add := call("todo_add", `{"items":[]}`)
	a := newAgent([]minyan.Plugin{TodoList(), Budget(30)}, add, add, minyan.Assistant("next run"))
	_, err := a.Prompt(context.Background(), "go")
	var failed *minyan.RunError
	if !errors.As(err, &failed) || !strings.Contains(err.Error(), "used 30 tokens") {
		t.Fatalf("got %v", err)
	}
	if _, err := a.Prompt(context.Background(), "again"); err != nil {
		t.Fatalf("a new run starts from zero, got %v", err)
	}
}

func TestTracing(t *testing.T) {
	var out bytes.Buffer
	no := func(context.Context, minyan.ToolCall) bool { return false }
	a := newAgent([]minyan.Plugin{TodoList(), Approval(no, "send_email"), Budget(45), Tracing(slog.New(slog.NewJSONHandler(&out, nil)))},
		call("todo_add", `{"items":["one"]}`), call("send_email", `{"to":"sam","body":"hi"}`), call("todo_done", `{"item":"one"}`))
	if _, err := a.Prompt(context.Background(), "go"); err == nil {
		t.Fatal("want the budget error")
	}

	type line struct {
		Msg, Run, System, Tool, Error string
		Call, Calls                   int
		Failed                        bool
		DurationMs                    *int `json:"duration_ms"`
		Args                          json.RawMessage
		Tools                         []string
		Usage                         struct{ Input, Output int }
		Messages                      []struct {
			Role    string
			Content minyan.Parts
		}
		Content minyan.Parts
	}
	var lines []line
	var order []string
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var v line
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Fatalf("%v: %s", err, l)
		}
		if v.Run == "" || len(lines) > 0 && v.Run != lines[0].Run {
			t.Fatalf("run id: %s", l)
		}
		lines, order = append(lines, v), append(order, v.Msg)
	}
	step := "llm request,llm response,tool start,tool end,"
	if got := strings.Join(order, ","); got != "run start,"+strings.Repeat(step, 3)+"run end" {
		t.Fatalf("order: %s", got)
	}
	req, res, start, end := lines[5], lines[6], lines[7], lines[8] // the second step
	if req.Call != 2 || !strings.Contains(req.System, "todo_add") || len(req.Tools) != 3 || len(req.Messages) != 3 ||
		req.Messages[0].Content[0].Text != "go" || req.Messages[2].Content[0].ToolOutput != "1 open" {
		t.Errorf("request: %+v", req)
	}
	if res.Call != 2 || res.Usage.Input != 10 || res.Usage.Output != 5 || res.DurationMs == nil || res.Content[0].ToolName != "send_email" {
		t.Errorf("response: %+v", res)
	}
	if string(start.Args) != `{"to":"sam","body":"hi"}` || !end.Failed || end.DurationMs != nil || lines[4].DurationMs == nil {
		t.Errorf("tool: %+v, %+v", start, end)
	}
	if last := lines[len(lines)-1]; last.Calls != 3 || last.Usage.Input != 30 || !strings.Contains(last.Error, "budget") {
		t.Errorf("run end: %+v", last)
	}
}
