// Command plain is the smallest possible agent: a model and a prompt. There is no system prompt
// and there are no tools unless you add them.
//
//	ANTHROPIC_API_KEY=... go run ./examples/plain
package main

import (
	"context"
	"log"

	"github.com/tzookb/pi-go/agent"
	"github.com/tzookb/pi-go/examples/internal/trace"
	"github.com/zendev-sh/goai/provider/anthropic"
)

func main() {
	a := agent.New(agent.Options{
		Model: anthropic.Chat("claude-opus-5-5"), // reads ANTHROPIC_API_KEY
	})
	a.Subscribe(trace.Print) // print what happens; remove it and nothing is printed

	if err := a.Prompt(context.Background(), agent.UserText("Say hello in five words.")); err != nil {
		log.Fatal(err)
	}
	if msg := a.LastError(); msg != "" {
		log.Fatal(msg)
	}
}
