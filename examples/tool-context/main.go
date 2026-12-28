// Command tool-context shows how to pass values that change per run or per request to tools:
// the current user, a tenant, an auth token, a trace span.
//
// Put them on the context.Context you pass to Prompt. The same ctx (with cancellation added)
// reaches every tool's Execute and every hook, so a BeforeToolCall hook can make permission
// decisions from it too. Keep the key type unexported and expose typed helpers, as here.
//
//	ANTHROPIC_API_KEY=... go run ./examples/tool-context
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/tzookb/pi-go/agent"
	"github.com/zendev-sh/goai/provider/anthropic"
)

type User struct {
	ID    string
	Name  string
	Admin bool
}

type userKey struct{}

func WithUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, userKey{}, u)
}

func UserFrom(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(userKey{}).(User)
	return u, ok
}

var ordersByUser = map[string][]string{
	"u1": {"#1001 keyboard", "#1002 mouse"},
	"u2": {"#2001 monitor"},
}

// MyOrdersTool answers for whoever is on the ctx, so one tool serves every user.
func MyOrdersTool() agent.Tool {
	return agent.Tool{
		Name:        "my_orders",
		Description: "List the current user's orders.",
		Parameters:  json.RawMessage(`{"type":"object"}`),
		Execute: func(ctx context.Context, _ string, _ json.RawMessage, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			u, ok := UserFrom(ctx)
			if !ok {
				return agent.ToolResult{}, fmt.Errorf("no user on context")
			}
			orders := ordersByUser[u.ID]
			if len(orders) == 0 {
				return agent.TextResult(u.Name+" has no orders.", nil), nil
			}
			return agent.TextResult(u.Name+"'s orders: "+strings.Join(orders, ", "), orders), nil
		},
	}
}

func AllOrdersTool() agent.Tool {
	return agent.Tool{
		Name:        "all_orders",
		Description: "List every user's orders. Admins only.",
		Parameters:  json.RawMessage(`{"type":"object"}`),
		Execute: func(ctx context.Context, _ string, _ json.RawMessage, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			var all []string
			for _, o := range ordersByUser {
				all = append(all, o...)
			}
			return agent.TextResult("All orders: "+strings.Join(all, ", "), all), nil
		},
	}
}

// adminOnly blocks all_orders unless the user on the ctx is an admin.
func adminOnly(ctx context.Context, c agent.ToolCallContext) *agent.BeforeToolCallResult {
	if c.ToolCall.Name != "all_orders" {
		return nil
	}
	if u, ok := UserFrom(ctx); !ok || !u.Admin {
		return &agent.BeforeToolCallResult{Block: true, Reason: "all_orders is for admins only"}
	}
	return nil
}

func newAgent() *agent.Agent {
	return agent.New(agent.Options{
		Model:        anthropic.Chat("claude-opus-5-5"),
		SystemPrompt: "You are a shop assistant. Use the order tools to answer.",
		Tools:        []agent.Tool{MyOrdersTool(), AllOrdersTool()},
		Loop:         agent.LoopConfig{BeforeToolCall: []agent.BeforeToolCallHook{adminOnly}},
	})
}

func main() {
	// In a server this happens per request, e.g. ctx := WithUser(r.Context(), userFromSession(r)).
	for _, u := range []User{{ID: "u1", Name: "Dana"}, {ID: "u2", Name: "Sam", Admin: true}} {
		fmt.Printf("=== as %s (admin=%v)\n", u.Name, u.Admin)
		a := newAgent()
		a.Subscribe(func(e agent.Event) {
			switch e.Type {
			case agent.EventMessageUpdate:
				if e.AssistantEvent != nil && e.AssistantEvent.Type == "text_delta" {
					fmt.Print(e.AssistantEvent.Delta)
				}
			case agent.EventToolExecutionEnd:
				if e.Result != nil {
					fmt.Printf("\n[%s] %s\n", e.ToolName, agent.Message{Content: e.Result.Content}.Text())
				}
			case agent.EventAgentEnd:
				fmt.Println()
			}
		})
		ctx := WithUser(context.Background(), u)
		if err := a.Prompt(ctx, agent.UserText("What are my orders? Then show me all orders in the shop.")); err != nil {
			log.Fatal(err)
		}
		if msg := a.LastError(); msg != "" {
			log.Fatal(msg)
		}
	}
}
