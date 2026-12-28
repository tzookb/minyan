package main

import (
	"context"
	"strings"
	"testing"

	"github.com/tzookb/pi-go/agent"
)

func TestCreateTicket(t *testing.T) {
	tests := []struct {
		name    string
		args    string
		want    string // substring of the result text
		wantErr bool
	}{
		{name: "required fields only", args: `{"title":"Typo on pricing","priority":"low"}`, want: "Created ticket #100 (low): Typo on pricing"},
		{name: "all fields", args: `{"title":"Login broken","priority":"high","tags":["login","auth"],"dueInDays":2}`, want: "Created ticket #100 (high): Login broken [login, auth]"},
		{name: "dueInDays 0 is allowed", args: `{"title":"Today","priority":"high","dueInDays":0}`, want: "Created ticket #100"},
		{name: "missing required field", args: `{"title":"No priority"}`, want: "priority", wantErr: true},
		{name: "value not in enum", args: `{"title":"Bad","priority":"urgent"}`, want: "Validation failed", wantErr: true},
		{name: "wrong type", args: `{"title":"Bad","priority":"low","dueInDays":"2"}`, want: "Validation failed", wantErr: true},
		{name: "unknown property", args: `{"title":"Bad","priority":"low","owner":"me"}`, want: "Validation failed", wantErr: true},
		{name: "rule checked in Execute: negative dueInDays", args: `{"title":"Bad","priority":"low","dueInDays":-1}`, want: "dueInDays must be 0 or more", wantErr: true},
		{name: "rule checked in Execute: high needs dueInDays", args: `{"title":"Bad","priority":"high"}`, want: "high priority tickets need dueInDays", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := agent.LoopConfig{Stream: scriptedModel(call{"create_ticket", tt.args})}
			out := agent.RunLoop(context.Background(), []agent.Message{agent.UserText("go")},
				&agent.Context{Tools: []agent.Tool{CreateTicketTool()}}, cfg, nil)
			res := toolResults(out)
			if len(res) != 1 {
				t.Fatalf("got %d tool results, want 1", len(res))
			}
			if got := res[0].Text(); !strings.Contains(got, tt.want) {
				t.Errorf("result %q does not contain %q", got, tt.want)
			}
			if res[0].IsError != tt.wantErr {
				t.Errorf("IsError = %v, want %v (%s)", res[0].IsError, tt.wantErr, res[0].Text())
			}
		})
	}
}

func TestTicketIDsIncrease(t *testing.T) {
	cfg := agent.LoopConfig{Stream: scriptedModel(
		call{"create_ticket", `{"title":"one","priority":"low"}`},
		call{"create_ticket", `{"title":"two","priority":"low"}`},
	)}
	out := agent.RunLoop(context.Background(), []agent.Message{agent.UserText("go")},
		&agent.Context{Tools: []agent.Tool{CreateTicketTool()}}, cfg, nil)
	var ids []int
	for _, r := range toolResults(out) {
		ids = append(ids, r.Details.(Ticket).ID)
	}
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("ids = %v, want two different ids", ids)
	}
}
