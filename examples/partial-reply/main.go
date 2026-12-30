// Command partial-reply streams an answer and saves the conversation, whatever happens to the
// answer on the way: finished, stopped with Ctrl-C, failed, or cut off by a crash.
//
//	ANTHROPIC_API_KEY=... go run ./examples/partial-reply "Tell me a long story"
//	ANTHROPIC_API_KEY=... go run ./examples/partial-reply "Go on"
//
// Press Ctrl-C in the middle of the first, or kill -9 it, and the second carries on from what had
// arrived. The conversation is in partial-reply.json; -file changes that.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// store keeps one conversation in a file.
type store struct {
	path  string
	every time.Duration // how often to save a reply that is still being written
}

func (s store) load() ([]minyan.Message, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var msgs []minyan.Message
	return msgs, json.Unmarshal(b, &msgs)
}

// save replaces the file in one step, so a crash leaves the old one or the new one.
//
// With a database, don't pass it the context of the run: that one is canceled when the user stops
// the reply, which is just when you want to save. Use context.WithoutCancel(ctx) and a timeout.
func (s store) save(msgs []minyan.Message) error {
	b, err := json.MarshalIndent(msgs, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// partial reports whether m is a reply that was stopped or failed before its end.
func partial(m minyan.Message) bool {
	return m.Role == minyan.RoleAssistant &&
		(m.StopReason == minyan.StopAborted || m.StopReason == minyan.StopError)
}

// keep is the policy, and yours to change: it keeps a partial reply if the user saw some of it.
// StopReason stays on the message, so a UI can mark it as stopped.
func keep(m minyan.Message) bool {
	return !partial(m) || strings.TrimSpace(m.Text()) != ""
}

// worthSaving returns the messages that keep accepts, linked to each other again.
func worthSaving(msgs []minyan.Message) []minyan.Message {
	var out []minyan.Message
	for _, m := range msgs {
		if keep(m) {
			out = append(out, m)
		}
	}
	return minyan.LinkMessages(nil, out...)
}

// ask streams the answer to out and saves the conversation as it grows.
func ask(ctx context.Context, a *minyan.Agent, s store, question string, out io.Writer) error {
	var failed error
	var saved time.Time
	for e, err := range a.Stream(ctx, question) {
		if err != nil {
			failed = err // stopped, or the model call failed; what had arrived is in a.Messages()
			break
		}
		switch e.Type {
		case minyan.EventMessageUpdate:
			_, failed = io.WriteString(out, e.TextDelta()) // fails when nobody is reading any more
			if failed == nil && time.Since(saved) >= s.every {
				// The agent adds the reply to its transcript when it ends. Until then, save it as if
				// it had been stopped here: after a crash, that is what happened.
				draft := *e.Message
				draft.StopReason = minyan.StopAborted
				failed = s.save(worthSaving(append(a.Messages(), draft)))
				saved = time.Now()
			}
		case minyan.EventMessageEnd: // the question, a tool result, a finished reply
			failed = s.save(worthSaving(a.Messages()))
		}
		if failed != nil {
			break // stops the run and waits for it to end
		}
	}
	return errors.Join(failed, s.save(worthSaving(a.Messages())))
}

func main() {
	file := flag.String("file", "partial-reply.json", "where the conversation is saved")
	flag.Parse()
	if flag.NArg() == 0 {
		log.Fatal(`usage: partial-reply "your question"`)
	}

	s := store{path: *file, every: time.Second}
	history, err := s.load()
	if err != nil {
		log.Fatal(err)
	}
	if n := len(history); n > 0 && partial(history[n-1]) {
		fmt.Printf("(the last reply was cut short after %d characters)\n\n", len([]rune(history[n-1].Text())))
	}
	a := minyan.New(minyan.Options{
		Model:    anthropic.Chat("claude-opus-5-5"), // reads ANTHROPIC_API_KEY
		Messages: history,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err = ask(ctx, a, s, strings.Join(flag.Args(), " "), os.Stdout)
	fmt.Println()
	switch {
	case errors.Is(err, context.Canceled):
		fmt.Println("(stopped; what had arrived is saved)")
	case err != nil:
		log.Fatal(err)
	}
}
