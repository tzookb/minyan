// Command plugin shows how to package tools and hooks that belong together as an minyan.Plugin, and
// how plugins add up: four of them, each in its own file, on one agent.
//
//	ANTHROPIC_API_KEY=... go run ./examples/plugin
//
// It asks you before it "sends" an email (nothing is really sent), and writes everything that went to
// and from the model to trace.jsonl. To read that:
//
//	jq . trace.jsonl
//	jq -c 'select(.msg == "llm response") | {call, duration_ms, first_token_ms, usage}' trace.jsonl
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"strings"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider/anthropic"
)

type emailArgs struct {
	To   string `json:"to"`
	Body string `json:"body"`
}

var sendEmail = minyan.NewTool("send_email", "Send an email.",
	func(_ context.Context, a emailArgs) (string, error) {
		return "Sent to " + a.To, nil // a real app would send it here
	})

func main() {
	out := flag.String("trace", "trace.jsonl", "file the trace is appended to")
	flag.Parse()

	// The trace holds whole conversations, so only you can read the file.
	file, err := os.OpenFile(*out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		log.Fatal(err)
	}
	defer file.Close()

	in := bufio.NewScanner(os.Stdin)
	ask := func(_ context.Context, call minyan.ToolCall) bool {
		fmt.Printf("\n[allow %s %s ? y/N] ", call.Name, call.Arguments)
		return in.Scan() && strings.EqualFold(strings.TrimSpace(in.Text()), "y")
	}

	// The model reads ANTHROPIC_API_KEY.
	a := minyan.Define(anthropic.Chat("claude-opus-5-6")).
		Tools(sendEmail).
		Plugin(TodoList).
		Plugin(func() minyan.Plugin { return Approval(ask, "send_email") }).
		Plugin(func() minyan.Plugin { return Budget(50_000) }).
		Plugin(func() minyan.Plugin { return Tracing(slog.New(slog.NewJSONHandler(file, nil))) }). // last, so closest to the model
		New()
	a.Subscribe(func(e minyan.Event) {
		switch e.Type {
		case minyan.EventMessageUpdate:
			fmt.Print(e.TextDelta())
		case minyan.EventToolStart:
			fmt.Printf("\n[tool] %s %s\n", e.ToolName, e.Args)
		}
	})

	if _, err := a.Prompt(context.Background(),
		"Plan it first, then write a haiku about rain and email it to sam@example.com."); err != nil {
		log.Fatal(err)
	}
	fmt.Println("\n\ntrace written to " + *out)
}
