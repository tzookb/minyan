// Command http-api is a backend service on top of minyan, with no UI: one endpoint
// answers with JSON when the run is over, the other streams the answer while it is written.
//
//	ANTHROPIC_API_KEY=... go run ./examples/http-api
//
//	curl localhost:8080/ask -d '{"question":"Do I need an umbrella in Lisbon?"}'
//	curl -N localhost:8080/ask/stream -d '{"question":"Do I need an umbrella in Lisbon?"}'
//
// Every request is a new conversation. To continue one, pass its saved messages as
// minyan.Options.Messages and save a.Messages() afterwards. There is no login: add yours before you
// listen on anything but this machine.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider/anthropic"
)

type weatherArgs struct {
	City string `json:"city" desc:"City name, e.g. Lisbon"`
}

var weather = minyan.NewTool("get_weather", "Current weather for a city",
	func(_ context.Context, a weatherArgs) (string, error) {
		return "Light rain, 16°C in " + a.City, nil // call your weather service here
	})

// newAgent makes the agent for one request. Agents are cheap: they hold a transcript, no connection.
func newAgent(stream minyan.StreamFn) *minyan.Agent {
	return minyan.New(minyan.Options{
		Model:        anthropic.Chat("claude-opus-5-5"), // reads ANTHROPIC_API_KEY
		SystemPrompt: "Answer in one or two sentences.",
		Tools:        []minyan.Tool{weather},
		Loop:         minyan.LoopConfig{Stream: stream},
	})
}

func newServer(stream minyan.StreamFn) http.Handler {
	mux := http.NewServeMux()

	// {"question"} in, {"answer"} out.
	mux.HandleFunc("POST /ask", func(w http.ResponseWriter, r *http.Request) {
		question, ok := readQuestion(w, r)
		if !ok {
			return
		}
		a := newAgent(stream)
		// The run ends when the client hangs up or after a minute, whichever is first.
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		reply, err := a.Prompt(ctx, question)
		if err != nil {
			log.Print(err)
			code := http.StatusBadGateway
			if errors.Is(err, context.DeadlineExceeded) {
				code = http.StatusGatewayTimeout
			}
			http.Error(w, "the model did not answer", code) // the cause is for the log
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"answer": reply.Text()})
	})

	// The same as server-sent events: {"text"} for each piece, {"tool"} when a tool starts, and
	// {"done"} or {"error"} at the end.
	mux.HandleFunc("POST /ask/stream", func(w http.ResponseWriter, r *http.Request) {
		question, ok := readQuestion(w, r)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		send := func(key string, value any) {
			b, _ := json.Marshal(map[string]any{key: value})
			fmt.Fprintf(w, "data: %s\n\n", b)
			_ = http.NewResponseController(w).Flush()
		}

		a := newAgent(stream)
		// The agent delivers one event at a time, all before Prompt returns, so writing from here
		// is safe. An minyan.Event is JSON too, but each update repeats the message so far.
		a.Subscribe(func(e minyan.Event) {
			if text := e.TextDelta(); text != "" {
				send("text", text)
			}
			if e.Type == minyan.EventToolStart {
				send("tool", e.ToolName)
			}
		})
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		if _, err := a.Prompt(ctx, question); err != nil {
			log.Print(err)
			send("error", "the model did not answer")
			return
		}
		send("done", true)
	})

	// Web pages open on this machine must not be able to spend your API key.
	return http.NewCrossOriginProtection().Handler(mux)
}

func readQuestion(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct{ Question string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil || in.Question == "" {
		http.Error(w, `send {"question": "..."}`, http.StatusBadRequest)
		return "", false
	}
	return in.Question, true
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on")
	flag.Parse()
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		log.Fatal("set ANTHROPIC_API_KEY")
	}
	srv := &http.Server{Addr: *addr, Handler: newServer(minyan.GoaiStream), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("listening on http://%s", srv.Addr)
	log.Fatal(srv.ListenAndServe())
}
