// Command approvals shows a tool that waits for a person. The program ends while it waits, and a later
// one goes on, as two requests to a backend would:
//
//	ANTHROPIC_API_KEY=... go run ./examples/approvals "Refund order 1042, it arrived broken"
//	ANTHROPIC_API_KEY=... go run ./examples/approvals -approve
//	ANTHROPIC_API_KEY=... go run ./examples/approvals -deny "It is past the 30 days"
//
// Refunds of up to 50 go through without asking. The conversation is kept in approvals.json.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider/anthropic"
)

type orderArgs struct {
	OrderID string `json:"order_id" desc:"For example 1042"`
}

type refundArgs struct {
	OrderID string  `json:"order_id" desc:"For example 1042"`
	Amount  float64 `json:"amount" desc:"In euros"`
}

var findOrder = minyan.NewTool("find_order", "Look up an order",
	func(_ context.Context, a orderArgs) (string, error) {
		return "Order " + a.OrderID + ": coffee machine, 120 euros, delivered yesterday", nil
	})

var refund = minyan.RequireApprovalWhen(
	minyan.NewTool("refund", "Refund an order", func(_ context.Context, a refundArgs) (string, error) {
		// A real tool also checks here that this user may refund this order.
		return fmt.Sprintf("Refunded %.2f euros for order %s", a.Amount, a.OrderID), nil
	}),
	func(_ context.Context, a refundArgs) bool { return a.Amount > 50 })

// The model reads ANTHROPIC_API_KEY.
var support = minyan.Define(anthropic.Chat("claude-opus-5-6")).
	System("You handle refunds for a shop. Look up the order first. Be brief.").
	Tools(findOrder, refund).
	MaxTurns(10)

const file = "approvals.json"

func main() {
	approve := flag.Bool("approve", false, "approve the calls that wait")
	deny := flag.String("deny", "", "deny the calls that wait, for this reason")
	flag.Parse()
	question := strings.Join(flag.Args(), " ")
	if !*approve && *deny == "" && question == "" {
		log.Fatal("ask for something, or use -approve or -deny")
	}

	a, err := load()
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	var reply minyan.Message
	if *approve || *deny != "" {
		var decisions []minyan.Decision
		for _, call := range a.PendingApprovals() {
			if *approve {
				decisions = append(decisions, minyan.Approve(call.ID))
			} else {
				decisions = append(decisions, minyan.Deny(call.ID, *deny))
			}
		}
		reply, err = a.Resume(ctx, decisions...)
	} else {
		reply, err = a.Prompt(ctx, question)
	}
	if saveErr := save(a); saveErr != nil {
		log.Fatal(saveErr)
	}

	if errors.Is(err, minyan.ErrNeedsApproval) {
		for _, call := range a.PendingApprovals() {
			fmt.Printf("Waiting for you: %s %s\n", call.Name, call.Arguments)
		}
		fmt.Println("Run this again with -approve or -deny \"reason\".")
		return
	}
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(reply.Text())
}

// load goes on with the saved conversation, or starts one.
func load() (*minyan.Agent, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return support.New(), nil
	}
	if err != nil {
		return nil, err
	}
	var msgs []minyan.Message
	if err := json.Unmarshal(b, &msgs); err != nil {
		return nil, err
	}
	return support.New(msgs...), nil
}

func save(a *minyan.Agent) error {
	b, err := json.MarshalIndent(a.Messages(), "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, b, 0o600)
}
