package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed all:web
var web embed.FS

// newServer returns the page and its API:
//
//	GET  /api/models               the models to pick from, default first
//	GET  /api/chats                saved conversations
//	POST /api/chats                {"model"}  start a conversation
//	GET  /api/chats/{id}           transcript, current model, whether a reply is in progress
//	GET  /api/chats/{id}/stream    the same as SSE, then the rest of the reply in progress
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

	mux.HandleFunc("GET /api/chats/{id}/stream", s.with(watchChat))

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
	updates, err := c.begin()
	if err != nil {
		fail(w, err)
		return
	}
	defer c.unwatch(updates)
	// The run is not tied to this request: closing the page drops the updates, but the reply goes
	// on and is saved. A page that opens the conversation meanwhile joins it with watchChat.
	s.runs.Go(func() { c.send(s.ctx, in.Text) })
	stream(w, r, updates)
}

// watchChat sends the conversation as it is, then the rest of the reply in progress, if any.
func watchChat(w http.ResponseWriter, r *http.Request, c *chat) {
	now, updates := c.watch()
	defer c.unwatch(updates)
	stream(w, r, updates, update{Type: "snapshot", Chat: &now})
}

// stream sends first and then updates as server-sent events, until updates is closed or the page
// goes away.
func stream(w http.ResponseWriter, r *http.Request, updates <-chan update, first ...update) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	out := http.NewResponseController(w)
	send := func(u update) error {
		b, err := json.Marshal(u)
		if err != nil {
			b, _ = json.Marshal(update{Type: "error", Text: err.Error()})
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return err
		}
		return out.Flush()
	}
	for _, u := range first {
		if send(u) != nil {
			return
		}
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case u, ok := <-updates:
			if !ok || send(u) != nil {
				return
			}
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

func replyChat(w http.ResponseWriter, c *chat) { reply(w, c.snapshot()) }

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
