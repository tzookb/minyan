// Command web is a chat app in the browser on top of minyan: saved conversations,
// streamed replies, attached files, and a model you can change in the middle of a conversation.
//
//	ANTHROPIC_API_KEY=... go run .     # in apps/web, then open http://127.0.0.1:8080
//
// The page and everything behind it is package chat in ../chat, which the desktop app uses too; here are
// the models and tools of this app. It has no login, so it only answers this machine. The model has a
// bash tool that runs commands as you, without asking, so mind what you attach: a file can hold
// instructions meant for the model.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/apps/chat"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// models lists what the user can pick; the first is the default. Any goai provider works here.
func models(window int) []chat.Model {
	claude := func(id, name string) chat.Model {
		return chat.Model{ID: id, Name: name, Window: window, New: func() (minyan.Model, error) { return anthropic.Chat(id), nil }}
	}
	return []chat.Model{
		claude("claude-haiku-5-5", "Haiku 5.5"),
		claude("claude-opus-5-6", "Opus 5.6"),
		claude("claude-sonnet-5-6", "Sonnet 5.6"),
		claude("claude-fable-5-2", "Fable 5.2"),
	}
}

func agent(c chat.Chat) minyan.Options {
	return minyan.Options{
		SystemPrompt: "You are chatting with the user in a web page. Keep answers short. Markdown is rendered.",
		Tools:        append(fakeTools(), chat.Bash(c.Folder, "ANTHROPIC_API_KEY=")),
		Loop:         minyan.LoopConfig{StreamOptions: minyan.StreamOptions{PromptCaching: true}},
	}
}

// defaultDir is ~/.minyan/chats.
func defaultDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".minyan", "chats")
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on")
	// The same folder and format as examples/chat-persist, so its conversations show up here too.
	dir := flag.String("dir", defaultDir(), "where conversations are saved")
	// One size for every model in the picker, so it has to fit the smallest. A low number, such as
	// 8000, is an easy way to see a compaction.
	window := flag.Int("context-window", 200_000, "context window in tokens; longer conversations are compacted")
	flag.Parse()

	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		log.Fatal("set ANTHROPIC_API_KEY")
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		log.Fatal(err)
	}

	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// Canceling stop also aborts the replies in progress, which are saved as far as they got.
	choices := models(*window)
	chats := chat.New(stop, chat.Options{
		Store:   chat.Files(*dir),
		Uploads: filepath.Join(*dir, "uploads"),
		Models:  func() []chat.Model { return choices },
		Agent:   agent,
		Page: chat.Page{
			Title: "Where to?",
			Text:  "Ask about the weather, the time, museums or restaurants in any city. The answers are made up: this is a demo.",
			Suggestions: []string{
				"Do I need an umbrella in Lisbon right now?",
				"Plan me an afternoon in Kyoto: a museum, then dinner",
				"What time is it in Oslo, and how clean is the air?",
			},
		},
	})
	srv := &http.Server{Addr: *addr, Handler: chat.LocalOnly(chats), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-stop.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	log.Printf("open http://%s (conversations in %s)", *addr, *dir)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	chats.Wait()
}
