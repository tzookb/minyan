package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/examples/internal/trace"
	"github.com/tzookb/minyan/prompt"
	"github.com/tzookb/minyan/tools/coding"
	"github.com/zendev-sh/goai/provider/anthropic"
)

func main() {
	ctx := context.Background()

	cwd, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}

	// Nothing is on by default: this example opts in to the coding tools and writes its own prompt.
	codingTools := coding.Core(cwd)

	a := minyan.New(minyan.Options{
		Model: anthropic.Chat("claude-opus-5-6"), // reads ANTHROPIC_API_KEY
		SystemPrompt: prompt.Build(prompt.Options{
			Instructions: "You help the user inspect files and run commands in " + cwd + ".",
			Tools:        codingTools,
			Guidelines: []string{
				"You are a super helpful assistant",
			},
		}),
		Tools: codingTools,
		Loop: minyan.LoopConfig{
			ConvertToLLM: trace.Requests, // print every request sent to the model
			BeforeToolCall: []minyan.BeforeToolCallHook{
				blockRmRf,
				// add more hooks here
			},
		},
	})

	// Steer once, when the first tool call starts. Subscribers run without the agent's lock held,
	// so calling Steer here is safe, and queuing it before the tool executes guarantees the loop
	// injects it after that tool's result, before the next LLM call.
	var steerOnce sync.Once

	a.Subscribe(trace.Print)
	a.Subscribe(func(e minyan.Event) {
		if e.Type == minyan.EventToolStart {
			steerOnce.Do(func() {
				fmt.Println("[steer] and whoami")
				a.Steer("and whoami")
			})
		}
	})

	// Prompt blocks until the run ends; the steer above is queued from inside the run.
	if _, err := a.Prompt(ctx, "list my files"); err != nil {
		log.Fatal(err)
	}
}

func blockRmRf(ctx context.Context, c minyan.ToolCallContext) *minyan.BeforeToolCallResult {
	if c.ToolCall.Name == "bash" && strings.Contains(string(c.Args), "rm -rf") {
		return minyan.Block("blocked by policy")
	}
	return nil
}
