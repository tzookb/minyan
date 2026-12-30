// Command plain is the smallest possible agent: a model and a prompt. There is no system prompt
// and there are no tools unless you add them.
//
//	ANTHROPIC_API_KEY=... go run ./examples/plain
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider/anthropic"
)

func main() {
	a := minyan.New(minyan.Options{
		Model: anthropic.Chat("claude-opus-5-6"), // reads ANTHROPIC_API_KEY
	})
	reply, err := a.Prompt(context.Background(), "Say hello in five words.")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(reply.Text())
}
