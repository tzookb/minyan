// Command plain is the smallest possible agent: a model and a prompt. There is no system prompt
// and there are no tools unless you add them.
//
//	ANTHROPIC_API_KEY=... go run ./examples/plain
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/tzookb/pi-go/agent"
	"github.com/zendev-sh/goai/provider/anthropic"
)

func main() {
	a := agent.New(agent.Options{
		Model: anthropic.Chat("claude-opus-5-5"), // reads ANTHROPIC_API_KEY
	})

	if err := a.Prompt(context.Background(), agent.UserText("Say hello in five words.")); err != nil {
		log.Fatal(err)
	}
	if msg := a.LastError(); msg != "" {
		log.Fatal(msg)
	}

	msgs := a.Messages()
	fmt.Println(msgs[len(msgs)-1].Text())
}
