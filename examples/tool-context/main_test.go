package main

import (
	"context"
	"strings"
	"testing"

	"github.com/tzookb/pi-go/agent"
	"github.com/zendev-sh/goai/provider"
)

// stubModel satisfies Agent's model requirement; the scripted Stream never calls it.
type stubModel struct{}

func (stubModel) ModelID() string { return "stub" }
func (stubModel) DoGenerate(context.Context, provider.GenerateParams) (*provider.GenerateResult, error) {
	return nil, nil
}
func (stubModel) DoStream(context.Context, provider.GenerateParams) (*provider.StreamResult, error) {
	return nil, nil
}

func TestUserFromContextReachesToolsAndHooks(t *testing.T) {
	dana := User{ID: "u1", Name: "Dana"}
	sam := User{ID: "u2", Name: "Sam", Admin: true}
	tests := []struct {
		name    string
		ctx     context.Context
		tool    string
		want    string
		wantErr bool
	}{
		{name: "tool sees the user", ctx: WithUser(context.Background(), dana), tool: "my_orders", want: "Dana's orders: #1001 keyboard, #1002 mouse"},
		{name: "same tool, other user", ctx: WithUser(context.Background(), sam), tool: "my_orders", want: "Sam's orders: #2001 monitor"},
		{name: "hook blocks non-admin", ctx: WithUser(context.Background(), dana), tool: "all_orders", want: "all_orders is for admins only", wantErr: true},
		{name: "hook allows admin", ctx: WithUser(context.Background(), sam), tool: "all_orders", want: "All orders:"},
		{name: "no user on context", ctx: context.Background(), tool: "my_orders", want: "no user on context", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Same tools and hook as newAgent, with the scripted model in place of Anthropic.
			a := agent.New(agent.Options{
				Model: stubModel{},
				Tools: []agent.Tool{MyOrdersTool(), AllOrdersTool()},
				Loop: agent.LoopConfig{
					Stream:         scriptedModel(call{tt.tool, `{}`}),
					BeforeToolCall: []agent.BeforeToolCallHook{adminOnly},
				},
			})
			if err := a.Prompt(tt.ctx, agent.UserText("go")); err != nil {
				t.Fatal(err)
			}
			res := toolResults(a.Messages())
			if len(res) != 1 {
				t.Fatalf("got %d tool results, want 1", len(res))
			}
			if got := res[0].Text(); !strings.Contains(got, tt.want) {
				t.Errorf("result %q does not contain %q", got, tt.want)
			}
			if res[0].IsError != tt.wantErr {
				t.Errorf("IsError = %v, want %v", res[0].IsError, tt.wantErr)
			}
		})
	}
}
