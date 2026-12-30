package main

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/tzookb/minyan"
)

type addArgs struct {
	Items []string `json:"items" desc:"What has to be done, one short sentence each"`
}

type doneArgs struct {
	Item string `json:"item" desc:"The item, word for word"`
}

// TodoList gives an agent a to-do list: two tools to change it, instructions on how to use it, and a
// hook that sends the agent back to work when it stops with items still open. The list belongs to
// one conversation, so call TodoList once for every agent.
func TodoList() minyan.Plugin {
	var (
		mu       sync.Mutex // tools can run in parallel
		open     []string
		reminded string // the open items at the last reminder
	)
	list := func() string { return "- " + strings.Join(open, "\n- ") }

	add := minyan.NewTool("todo_add", "Add items to the to-do list.",
		func(_ context.Context, a addArgs) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			open = append(open, a.Items...)
			return fmt.Sprintf("%d open", len(open)), nil
		})
	done := minyan.NewTool("todo_done", "Check off an item of the to-do list.",
		func(_ context.Context, a doneArgs) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			for i, item := range open {
				if item == a.Item {
					open = append(open[:i], open[i+1:]...)
					return fmt.Sprintf("%d open", len(open)), nil
				}
			}
			return "", fmt.Errorf("no open item %q", a.Item)
		})

	return minyan.Plugin{
		Name:         "todo",
		SystemPrompt: "For work with several steps, plan them with todo_add and check each one off with todo_done.",
		Tools:        []minyan.Tool{add, done},
		// Runs when the agent is about to stop.
		GetFollowUpMessages: []minyan.GetMessagesHook{func() []minyan.Message {
			mu.Lock()
			defer mu.Unlock()
			// Remind once: if nothing changed since, the agent may stop.
			if len(open) == 0 || list() == reminded {
				return nil
			}
			reminded = list()
			return []minyan.Message{minyan.User("These items are still open:\n" + reminded)}
		}},
	}
}
