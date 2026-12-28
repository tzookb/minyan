package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/tzookb/pi-go/agent"
	"github.com/tzookb/pi-go/examples/internal/trace"
	"github.com/tzookb/pi-go/prompt"
	"github.com/tzookb/pi-go/tools/coding"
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

	a := agent.New(agent.Options{
		Model: anthropic.Chat("claude-opus-5-5"), // reads ANTHROPIC_API_KEY
		SystemPrompt: prompt.Build(prompt.Options{
			Instructions: "You help the user inspect files and run commands in " + cwd + ".",
			Tools:        codingTools,
			Guidelines: []string{
				"You are a super helpful assistant",
			},
		}),
		Tools: codingTools,
		Loop: agent.LoopConfig{
			ConvertToLLM: trace.Requests, // print every request sent to the model
			BeforeToolCall: []agent.BeforeToolCallHook{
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
	a.Subscribe(func(e agent.Event) {
		if e.Type == agent.EventToolExecutionStart {
			steerOnce.Do(func() {
				fmt.Println("[steer] and whoami")
				a.Steer(agent.UserText("and whoami"))
			})
		}
	})

	// Prompt blocks until the run ends; the steer above is queued from inside the run.
	if err := a.Prompt(ctx, agent.UserText("list my files")); err != nil {
		log.Fatal(err)
	}
	if msg := a.LastError(); msg != "" {
		log.Fatal(msg)
	}
}

func blockRmRf(ctx context.Context, c agent.ToolCallContext) *agent.BeforeToolCallResult {
	if c.ToolCall.Name == "bash" && strings.Contains(string(c.Args), "rm -rf") {
		return &agent.BeforeToolCallResult{Block: true, Reason: "blocked by policy"}
	}
	return nil
}
