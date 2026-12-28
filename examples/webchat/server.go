package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"

	"github.com/tzookb/pi-go/agent"
)

//go:embed all:web
var web embed.FS

// newServer returns the page and its API:
//
//	GET  /api/models               the models to pick from, default first
//	GET  /api/chats                saved conversations
//	POST /api/chats                {"model"}  start a conversation
//	GET  /api/chats/{id}           transcript, current model, whether a reply is in progress
//	PUT  /api/chats/{id}/model     {"model"}  change the model
//	POST /api/chats/{id}/messages  {"text"}   send a message; the reply streams back as SSE
//	POST /api/chats/{id}/stop      stop the reply in progress
func newServer(s *chats) http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(static))

	mux.HandleFunc("GET /api/models", func(w http.ResponseWriter, _ *http.Request) { reply(w, models) })

	mux.HandleFunc("GET /api/chats", func(w http.ResponseWriter, _ *http.Request) {
		rows, err := s.list()
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, rows)
	})

	mux.HandleFunc("POST /api/chats", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Model string }
		if !read(w, r, &in) {
			return
		}
		c, err := s.create(in.Model)
		if err != nil {
			fail(w, err)
			return
		}
		replyChat(w, c)
	})

	mux.HandleFunc("GET /api/chats/{id}", s.with(func(w http.ResponseWriter, _ *http.Request, c *chat) { replyChat(w, c) }))

	mux.HandleFunc("PUT /api/chats/{id}/model", s.with(func(w http.ResponseWriter, r *http.Request, c *chat) {
		var in struct{ Model string }
		if !read(w, r, &in) {
			return
		}
		if err := c.setModel(in.Model); err != nil {
			fail(w, err)
			return
		}
		replyChat(w, c)
	}))

	mux.HandleFunc("POST /api/chats/{id}/stop", s.with(func(w http.ResponseWriter, _ *http.Request, c *chat) {
		c.agent.Abort()
		w.WriteHeader(http.StatusNoContent)
	}))

	mux.HandleFunc("POST /api/chats/{id}/messages", s.with(s.sendMessage))

	// Other sites open in the same browser must not be able to spend your API key.
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *chats) sendMessage(w http.ResponseWriter, r *http.Request, c *chat) {
	var in struct{ Text string }
	if !read(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Text) == "" {
		http.Error(w, "the message is empty", http.StatusBadRequest)
		return
	}
	if err := c.begin(); err != nil {
		fail(w, err)
		return
	}

	// The run is not tied to this request: closing the page drops the updates, but the reply is
	// finished and saved, and is there when the page opens again.
	updates := make(chan update, 64)
	s.runs.Go(func() {
		defer close(updates)
		c.send(s.ctx, in.Text, func(u update) {
			select {
			case updates <- u:
			case <-r.Context().Done():
			}
		})
	})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	out := http.NewResponseController(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case u, ok := <-updates:
			if !ok {
				return
			}
			b, err := json.Marshal(u)
			if err != nil {
				b, _ = json.Marshal(update{Type: "error", Text: err.Error()})
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return
			}
			_ = out.Flush()
		}
	}
}

// with looks up the conversation named in the path.
func (s *chats) with(h func(http.ResponseWriter, *http.Request, *chat)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := s.get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		h(w, r, c)
	}
}

func replyChat(w http.ResponseWriter, c *chat) {
	// Read the state first: if the run ends in between, the page asks once more than it needs to,
	// instead of missing the end of the reply.
	model, running := c.state()
	msgs := c.agent.Messages()
	if msgs == nil {
		msgs = []agent.Message{}
	}
	reply(w, map[string]any{"id": c.id, "model": model, "running": running, "messages": msgs})
}

func read(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, errNotFound):
		code = http.StatusNotFound
	case errors.Is(err, errBusy):
		code = http.StatusConflict
	case errors.Is(err, errUnknownModel):
		code = http.StatusBadRequest
	}
	http.Error(w, err.Error(), code)
}
