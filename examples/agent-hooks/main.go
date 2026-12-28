package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/tzookb/pi-go/agent"
	"github.com/tzookb/pi-go/prompt"
	"github.com/tzookb/pi-go/tools"
	"github.com/zendev-sh/goai/provider/anthropic"
)

func main() {
	ctx := context.Background()

	cwd, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}

	codingTools := tools.Coding(cwd)

	a := agent.New(agent.Options{
		Model:        anthropic.Chat("claude-opus-5-5"), // reads ANTHROPIC_API_KEY
		SystemPrompt: prompt.Build(prompt.Options{Tools: codingTools, Cwd: cwd}),
		Tools:        codingTools,
		Loop: agent.LoopConfig{
			BeforeToolCall: []agent.BeforeToolCallHook{
				blockRmRf,
				// add more hooks here
			},
		},
	})

	a.Subscribe(func(e agent.Event) {
		switch e.Type {
		case agent.EventMessageUpdate:
			if e.AssistantEvent != nil && e.AssistantEvent.Type == "text_delta" {
				fmt.Print(e.AssistantEvent.Delta)
			}
		case agent.EventToolExecutionStart:
			fmt.Printf("\n[tool] %s %s\n", e.ToolName, e.Args)
		case agent.EventAgentEnd:
			fmt.Println()
		}
	})

	// Prompt blocks until the run ends, so run it in a goroutine and wait on its result.
	// (WaitForIdle right after `go a.Prompt` can return before the run has even started.)
	done := make(chan error, 1)
	go func() { done <- a.Prompt(ctx, agent.UserText("add tests for config")) }()
	a.Steer(agent.UserText("use table-driven tests"))

	if err := <-done; err != nil {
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
