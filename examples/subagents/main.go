// Command subagents is a chat whose agent hands work to sub-agents, which run in the background. You
// can go on talking to it while they work, and it tells you when they are done.
//
//	ANTHROPIC_API_KEY=... go run ./examples/subagents
//
// Try "Have two writers each write a story about rain, one sad and one funny", then ask how it is
// going, or ask for a change to one of them.
package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/plugins/subagents"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// newChat returns the main agent, its sub-agents, and a channel that says when one of them is done.
func newChat(loop minyan.LoopConfig) (*minyan.Agent, *subagents.Subagents, <-chan struct{}) {
	model := anthropic.Chat("claude-opus-5-6") // reads ANTHROPIC_API_KEY
	loop.MaxTurns = 20

	done := make(chan struct{}, 1)
	subs := subagents.New(subagents.Options{
		Agents: []subagents.Agent{{
			Name:        "writer",
			Description: "Writes and edits short texts. Tell it the topic, the tone and the length.",
			New: func(id string) *minyan.Agent {
				return minyan.New(minyan.Options{Model: model, Loop: loop, SystemPrompt: "You are a writer. Answer with the text only."})
			},
		}},
		MaxRunning: 4,
		OnDone: func(c subagents.Conversation) {
			fmt.Printf("\n[%s: %s]\n", c.ID, c.Status)
			select {
			case done <- struct{}{}:
			default: // already told: Notices has them all
			}
		},
	})
	a := minyan.New(minyan.Options{
		Model:        model,
		SystemPrompt: "Leave all writing to your sub-agents.",
		Plugins:      []minyan.Plugin{subs.Plugin()},
		Loop:         loop,
	})
	return a, subs, done
}

// chat answers what the user types, and lets the agent speak up when a sub-agent is done. Only this
// goroutine prompts the agent, so it is never busy.
func chat(ctx context.Context, a *minyan.Agent, subs *subagents.Subagents, lines <-chan string, done <-chan struct{}) {
	for {
		var msgs []minyan.Message
		select {
		case line, ok := <-lines:
			if !ok {
				return
			}
			msgs = append(msgs, minyan.User(line))
		case <-done:
			msgs = subs.Notices() // none when the last run already took them
		}
		if len(msgs) == 0 {
			continue
		}
		if _, err := a.Send(ctx, msgs...); err != nil {
			fmt.Printf("\n(stopped: %v)", err)
		}
		fmt.Print("\n> ")
	}
}

func main() {
	a, subs, done := newChat(minyan.LoopConfig{})
	defer subs.Close()
	a.Subscribe(func(e minyan.Event) {
		if e.Type == minyan.EventToolStart {
			fmt.Printf("\n[tool] %s %s\n", e.ToolName, e.Args)
		}
		fmt.Print(e.TextDelta())
	})

	lines := make(chan string)
	go func() {
		defer close(lines)
		in := bufio.NewScanner(os.Stdin)
		for in.Scan() {
			if line := strings.TrimSpace(in.Text()); line != "" {
				lines <- line
			}
		}
		if err := in.Err(); err != nil {
			log.Print(err)
		}
	}()
	fmt.Print("Type a message. Ctrl-D quits, and stops the sub-agents.\n> ")
	chat(context.Background(), a, subs, lines, done)
}
