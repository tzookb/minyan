// Command web is a chat app in the browser on top of minyan: saved conversations,
// streamed replies, attached files, and a model you can change in the middle of a conversation.
//
//	ANTHROPIC_API_KEY=... go run .     # in apps/web, then open http://127.0.0.1:8080
//
// chat.go is where the app uses the library, files.go keeps attached files and lets the model open them,
// store.go keeps conversations on disk, and server.go is the HTTP API. It has no login, so it only
// answers this machine. The model has a bash tool that runs commands as you, without asking, so
// mind what you attach: a file can hold instructions meant for the model.
//
// ui/ is the source of the page: React with shadcn/ui's AI Elements. dist/ is its build, which is
// committed so that running the app needs no Node. After changing ui/, rebuild it:
//
//	cd apps/web/ui && npm install && npm run build
//
// or, with the Go server running, use npm run dev there for live reload.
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
)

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
	chats := newChats(stop, *dir, minyan.GoaiStream, *window)
	srv := &http.Server{Addr: *addr, Handler: newServer(chats), ReadHeaderTimeout: 10 * time.Second}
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
	chats.wait()
}
