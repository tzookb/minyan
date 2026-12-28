package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/tzookb/pi-go/agent"
	"github.com/tzookb/pi-go/prompt"
	"github.com/tzookb/pi-go/tools/coding"
	"github.com/zendev-sh/goai/provider"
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
			ConvertToLLM: logContext,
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

	a.Subscribe(func(e agent.Event) {
		switch e.Type {
		case agent.EventMessageEnd:
			switch e.Message.Role {
			case agent.RoleUser:
				fmt.Printf("\n[user] %s\n", e.Message.Text())
			case agent.RoleAssistant:
				fmt.Printf("\n[llm] stop=%s usage=%v\n", e.Message.StopReason, e.Message.Usage)
				if e.Message.ErrorMessage != "" {
					fmt.Printf("[llm] error: %s\n", e.Message.ErrorMessage)
				}
			case agent.RoleToolResult:
				fmt.Printf("[tool-result] %s error=%v\n%s\n", e.Message.ToolName, e.Message.IsError, truncate(e.Message.Text(), 500))
			}
		case agent.EventMessageUpdate:
			if e.AssistantEvent != nil && e.AssistantEvent.Type == "text_delta" {
				fmt.Print(e.AssistantEvent.Delta)
			}
		case agent.EventToolExecutionStart:
			fmt.Printf("\n[tool-start] %s %s\n", e.ToolName, e.Args)
			steerOnce.Do(func() {
				fmt.Println("[steer] and whoami")
				a.Steer(agent.UserText("and whoami"))
			})
		case agent.EventToolExecutionEnd:
			var ms int64
			if e.DurationMs != nil {
				ms = *e.DurationMs
			}
			fmt.Printf("\n[tool-end] %s %dms error=%v\n", e.ToolName, ms, e.IsError)
		case agent.EventAgentStart:
			fmt.Println("------start------")
		case agent.EventAgentEnd:
			fmt.Println("------end------")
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

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("... (%d more bytes)", len(s)-n)
}

// logContext wraps the default conversion and prints exactly which messages go to the LLM
// on every call, so you can verify the full transcript is sent.
func logContext(msgs []agent.Message) []provider.Message {
	out := agent.DefaultConvertToLLM(msgs)
	fmt.Printf("\n===== LLM request: %d messages =====\n", len(out))
	for i, m := range out {
		for _, p := range m.Content {
			var body string
			switch {
			case p.Text != "":
				body = p.Text
			case p.ToolOutput != "":
				body = "result: " + p.ToolOutput
			case len(p.ToolInput) > 0:
				body = "call " + p.ToolName + " " + string(p.ToolInput)
			}
			fmt.Printf("  #%d %-9s %-12s %s\n", i, m.Role, p.Type, oneLine(truncate(body, 80)))
		}
	}
	fmt.Println("=====================================")
	return out
}

func oneLine(s string) string { return strings.ReplaceAll(s, "\n", "\\n") }
