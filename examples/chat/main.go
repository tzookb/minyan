// Command chat is an interactive conversation in the terminal: type a message, watch the reply
// stream in, type the next one. The agent keeps the transcript, so every prompt continues the
// same conversation.
//
//	ANTHROPIC_API_KEY=... go run ./examples/chat
//
// Commands: /reset starts a new conversation, /exit (or Ctrl-D) quits. Ctrl-C stops the reply
// in progress, or quits when the agent is idle.
package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"

	"github.com/tzookb/pi-go/agent"
	"github.com/tzookb/pi-go/examples/internal/faketools"
	"github.com/zendev-sh/goai/provider/anthropic"
)

func main() {
	var loop agent.LoopConfig
	loop.StreamOptions.PromptCaching = true // each prompt re-reads the earlier turns from the cache

	a := agent.New(agent.Options{
		Model:        anthropic.Chat("claude-opus-5-5"), // reads ANTHROPIC_API_KEY
		SystemPrompt: "You are chatting with the user in a terminal.",
		// Fake tools (weather, time, museums, ...), all deferred: none of their definitions is in
		// the model's context. The model searches for what it needs and the loop loads the match.
		Tools: faketools.Deferred(),
		Loop:  loop,
	})

	// Print the reply as it streams, and one line per tool call.
	a.Subscribe(func(e agent.Event) {
		switch e.Type {
		case agent.EventMessageUpdate:
			if ae := e.AssistantEvent; ae != nil && ae.Type == "text_delta" {
				fmt.Print(ae.Delta)
			}
		case agent.EventToolExecutionStart:
			fmt.Printf("\n[tool] %s %s\n", e.ToolName, e.Args)
		case agent.EventToolExecutionEnd:
			if e.IsError {
				fmt.Printf("[tool] %s failed\n", e.ToolName)
			}
		}
	})

	// Ctrl-C aborts the run in flight; with nothing running it quits.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	go func() {
		for range interrupts {
			if !a.IsStreaming() {
				fmt.Println()
				os.Exit(0)
			}
			a.Abort()
		}
	}()

	ctx := context.Background()
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 1024*1024) // allow long pasted lines

	for {
		fmt.Print("\nyou> ")
		if !in.Scan() {
			fmt.Println()
			break // Ctrl-D or a closed stdin
		}
		line := strings.TrimSpace(in.Text())
		switch line {
		case "":
			continue
		case "/exit", "/quit":
			return
		case "/reset":
			a.Reset()
			fmt.Println("(new conversation)")
			continue
		}

		fmt.Print("\nassistant> ")
		// Prompt blocks until the run ends: the reply, and any tool calls on the way to it.
		if err := a.Prompt(ctx, agent.UserText(line)); err != nil {
			log.Fatal(err)
		}
		fmt.Println()
		// A failed or aborted run does not end the chat; the next prompt carries on from here.
		if msg := a.LastError(); msg != "" {
			fmt.Println("(stopped: " + msg + ")")
		}
	}
	if err := in.Err(); err != nil {
		log.Fatal(err)
	}
}
