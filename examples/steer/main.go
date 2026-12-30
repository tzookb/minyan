// Command steer is a chat that listens while it replies. Type during a reply and press Enter:
//
//	in Celsius, please        the model sees it at its next step, after the tool calls in progress
//	/later and tomorrow?      waits until the agent is done with everything else
//	/now forget it, do Rome   stops the reply and answers this instead
//	/stop                     stops the reply and drops what is queued (so does Ctrl-C)
//
//	ANTHROPIC_API_KEY=... go run ./examples/steer
//
// Try "Count the visitors in Lisbon, Porto and Faro, one at a time", which takes a few seconds.
package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// chat takes messages at any time. When no run is active a message starts one, else it is queued.
type chat struct {
	agent *minyan.Agent
	done  func(error) // called after each run

	// mu makes "is a run active?" and what follows from it one step. Without it a message could be
	// queued just after the run looked for the last time, and wait there until the next one.
	mu      sync.Mutex
	running bool
	runs    sync.WaitGroup
}

// say is for the next step of the run.
func (c *chat) say(text string) { c.queueOrStart(text, func() { c.agent.Steer(text) }) }

// later is for when the run would otherwise end.
func (c *chat) later(text string) { c.queueOrStart(text, func() { c.agent.FollowUp(text) }) }

// now stops the reply in progress and answers text instead. The model still sees the part of the
// reply that had arrived. Abort comes first: an aborted run leaves the queue alone, so text is
// there for the next one.
func (c *chat) now(text string) {
	c.queueOrStart(text, func() {
		c.agent.Abort()
		c.agent.Steer(text)
	})
}

// stop ends the reply in progress, and drops the queue so that nothing starts after it.
func (c *chat) stop() (stopped bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.agent.ClearQueues()
	c.agent.Abort()
	return c.running
}

func (c *chat) queueOrStart(text string, queue func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running {
		queue()
		return
	}
	c.running = true
	c.runs.Go(func() { c.run(text) })
}

// run answers text, then whatever is still queued.
func (c *chat) run(text string) {
	_, err := c.agent.Prompt(context.Background(), text)
	for {
		c.done(err)
		if c.idle() {
			return
		}
		_, err = c.agent.Continue(context.Background()) // takes the queued messages
	}
}

func (c *chat) idle() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.running = c.agent.HasQueuedMessages()
	return !c.running
}

type cityArgs struct {
	City string `json:"city"`
}

func main() {
	count := minyan.NewTool("count_visitors", "Count today's visitors of a city. Takes a few seconds.",
		func(ctx context.Context, a cityArgs) (string, error) {
			select {
			case <-time.After(3 * time.Second):
				return fmt.Sprintf("%d visitors in %s", 1000*len(a.City), a.City), nil
			case <-ctx.Done(): // /now and /stop don't have to wait for the tool
				return "", ctx.Err()
			}
		})
	a := minyan.New(minyan.Options{
		Model: anthropic.Chat("claude-opus-5-6"), // reads ANTHROPIC_API_KEY
		Tools: []minyan.Tool{count},
	})
	a.Subscribe(func(e minyan.Event) {
		switch {
		case e.Type == minyan.EventToolStart:
			fmt.Printf("\n[tool] %s %s\n", e.ToolName, e.Args)
		case e.Type == minyan.EventMessageEnd && e.Message.Role == minyan.RoleUser:
			// A queued message joins the transcript here, not when it is typed. An app that saves on
			// this event has not saved the ones still waiting.
			fmt.Printf("\n[the model now sees] %s\n", e.Message.Text())
		}
		fmt.Print(e.TextDelta())
	})
	c := &chat{agent: a, done: func(err error) {
		if err != nil {
			fmt.Printf("\n(stopped: %v)", err)
		}
		fmt.Print("\n")
	}}

	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	go func() {
		for range interrupts {
			if !c.stop() {
				os.Exit(0)
			}
		}
	}()

	fmt.Println("Type a message. While it replies: text, /later text, /now text or /stop. Ctrl-D quits.")
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for in.Scan() {
		command, rest, _ := strings.Cut(strings.TrimSpace(in.Text()), " ")
		rest = strings.TrimSpace(rest)
		switch {
		case command == "/stop":
			c.stop()
		case command == "/later" && rest != "":
			c.later(rest)
		case command == "/now" && rest != "":
			c.now(rest)
		case command == "/later" || command == "/now":
			fmt.Println("(add a message after " + command + ")")
		case command != "":
			c.say(strings.TrimSpace(in.Text()))
		}
	}
	c.runs.Wait() // let the reply in progress finish
	if err := in.Err(); err != nil {
		log.Fatal(err)
	}
}
