// Command chat-persist is the chat example with conversations saved to disk, so you can quit and
// pick an old one up later. Each conversation is one JSONL file: one transcript message per line,
// appended as the message finishes.
//
//	ANTHROPIC_API_KEY=... go run ./examples/chat-persist                  # new conversation
//	ANTHROPIC_API_KEY=... go run ./examples/chat-persist -list            # saved conversations
//	ANTHROPIC_API_KEY=... go run ./examples/chat-persist -resume last     # carry on with the newest
//	ANTHROPIC_API_KEY=... go run ./examples/chat-persist -resume <id>     # carry on with a given one
//
// Conversations live in ~/.minyan/chats; -dir changes that. /exit (or Ctrl-D) quits. Ctrl-C stops
// the reply in progress, or quits when the agent is idle.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/examples/internal/chatdir"
	"github.com/tzookb/minyan/examples/internal/faketools"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// load reads a saved conversation. minyan.Message has a stable JSON form, tool calls and
// reasoning signatures included, so what comes back is what the agent held when it was saved.
func load(path string) ([]minyan.Message, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var msgs []minyan.Message
	dec := json.NewDecoder(f)
	for {
		var m minyan.Message
		if err := dec.Decode(&m); errors.Is(err, io.EOF) {
			return msgs, nil
		} else if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		msgs = append(msgs, m)
	}
}

// ids returns the saved conversation ids, oldest first. Ids are start times, so they sort by age.
func ids(dir string) []string {
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	sort.Strings(files)
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = strings.TrimSuffix(filepath.Base(f), ".jsonl")
	}
	return out
}

// list prints every saved conversation with its size and how it started.
func list(dir string) {
	all := ids(dir)
	if len(all) == 0 {
		fmt.Println("no saved conversations in " + dir)
		return
	}
	for _, id := range all {
		msgs, err := load(filepath.Join(dir, id+".jsonl"))
		if err != nil {
			fmt.Printf("%s  (unreadable: %v)\n", id, err)
			continue
		}
		first := ""
		for _, m := range msgs {
			if m.Role == minyan.RoleUser {
				first = short(m.Text(), 60)
				break
			}
		}
		fmt.Printf("%s  %3d messages  %s\n", id, len(msgs), first)
	}
}

// replay prints the text of an earlier conversation, so a resumed chat shows where it left off.
func replay(msgs []minyan.Message) {
	for _, m := range msgs {
		text := strings.TrimSpace(m.Text())
		switch {
		case m.Role == minyan.RoleUser:
			fmt.Printf("\nyou> %s\n", text)
		case m.Role == minyan.RoleAssistant && text != "":
			fmt.Printf("\nassistant> %s\n", text)
		}
	}
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func main() {
	dir := flag.String("dir", chatdir.Default(), "where conversations are saved")
	resume := flag.String("resume", "", `id of a saved conversation to continue, or "last" for the newest`)
	doList := flag.Bool("list", false, "list saved conversations and exit")
	flag.Parse()

	if *doList {
		list(*dir)
		return
	}

	// Pick the conversation: a saved one, or a new id.
	id := time.Now().Format("20060102-150405")
	var history []minyan.Message
	if *resume != "" {
		id = *resume
		if id == "last" {
			all := ids(*dir)
			if len(all) == 0 {
				log.Fatal("no saved conversations in " + *dir)
			}
			id = all[len(all)-1]
		}
		var err error
		if history, err = load(filepath.Join(*dir, id+".jsonl")); err != nil {
			log.Fatalf("cannot resume %q: %v (try -list)", id, err)
		}
	}

	if err := os.MkdirAll(*dir, 0o700); err != nil {
		log.Fatal(err)
	}
	path := filepath.Join(*dir, id+".jsonl")
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		log.Fatal(err)
	}
	defer file.Close()

	var loop minyan.LoopConfig
	loop.StreamOptions.PromptCaching = true
	// A conversation that outgrows this goes on from a summary. The file keeps every message.
	loop.Compaction.ContextWindow = 200_000

	a := minyan.New(minyan.Options{
		Model:        anthropic.Chat("claude-opus-5-6"), // reads ANTHROPIC_API_KEY
		SystemPrompt: "You are chatting with the user in a terminal.",
		// Fake tools (weather, time, museums, ...), all deferred: none of their definitions is in
		// the model's context. The model searches for what it needs and the loop loads the match.
		Tools: faketools.Deferred(),
		// Restoring is this one field: the saved messages become the agent's transcript. Only the
		// transcript is saved; the system prompt and tools are set again here on every start.
		Messages: history,
		Loop:     loop,
	})

	a.Subscribe(func(e minyan.Event) {
		switch e.Type {
		case minyan.EventMessageEnd:
			// Saving is this one event: it fires once for every message the agent adds to its
			// transcript (user, assistant, tool result, compaction), in transcript order. Appending each
			// one as it lands means a crash or Ctrl-C loses nothing that was already finished. A reply
			// stopped by Ctrl-C or an error is saved too, as far as it got, with its StopReason. To
			// decide which of those to keep, and to survive a crash mid-reply: examples/partial-reply.
			line, err := json.Marshal(e.Message)
			if err == nil {
				_, err = file.Write(append(line, '\n'))
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "\n(not saved: %v)\n", err)
			}
		case minyan.EventMessageUpdate:
			fmt.Print(e.TextDelta())
		case minyan.EventCompactionStart:
			fmt.Print("\n[compacting the conversation]\n")
		case minyan.EventToolStart:
			fmt.Printf("\n[tool] %s %s\n", e.ToolName, e.Args)
		case minyan.EventToolEnd:
			if e.IsError {
				fmt.Printf("[tool] %s failed\n", e.ToolName)
			}
		}
	})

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

	if len(history) > 0 {
		fmt.Printf("resumed %s (%d messages)\n", id, len(history))
		replay(history)
	} else {
		fmt.Printf("new conversation %s, saved to %s\n", id, path)
	}

	ctx := context.Background()
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for {
		fmt.Print("\nyou> ")
		if !in.Scan() {
			fmt.Println()
			break
		}
		line := strings.TrimSpace(in.Text())
		switch line {
		case "":
			continue
		case "/exit", "/quit":
			return
		}

		fmt.Print("\nassistant> ")
		_, err := a.Prompt(ctx, line)
		fmt.Println()
		if err != nil {
			fmt.Printf("(stopped: %v)\n", err)
		}
	}
	if err := in.Err(); err != nil {
		log.Fatal(err)
	}
}
