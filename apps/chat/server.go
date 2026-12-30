package chat

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
)

//go:embed all:dist
var dist embed.FS

// routes returns the page and its API:
//
//	GET  /api/page                 Options.Page
//	GET  /api/models               the models to pick from, default first
//	GET  /api/chats                saved conversations
//	POST /api/chats                {"model"}  start a conversation
//	GET  /api/chats/{id}           transcript, current model, whether a reply is in progress
//	GET  /api/chats/{id}/stream    the same as SSE, then the rest of the reply in progress
//	PUT  /api/chats/{id}/model     {"model"}  change the model
//	POST /api/chats/{id}/messages  {"text", "files"}  send a message with uploaded files, by
//	                               the names their uploads returned; the reply streams back as SSE
//	POST /api/chats/{id}/files?name=...    upload a file (the body); returns {"name"}
//	GET  /api/chats/{id}/files/{name}      an attached image
//	                               with ?wait=no it only starts, to be followed with stream or Watch
//	POST /api/chats/{id}/approvals/{ask}  {"allow", "always"}  answer whether a tool may run
//	POST /api/chats/{id}/stop      stop the reply in progress
//	DELETE /api/chats/{id}         delete a conversation and its files
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(dist, "dist")
	mux.Handle("GET /", http.FileServerFS(static))

	mux.HandleFunc("GET /api/models", func(w http.ResponseWriter, _ *http.Request) { reply(w, append([]Model{}, s.opts.Models()...)) })

	mux.HandleFunc("GET /api/page", func(w http.ResponseWriter, _ *http.Request) { reply(w, s.opts.Page) })

	mux.HandleFunc("GET /api/chats", func(w http.ResponseWriter, _ *http.Request) {
		rows, err := s.opts.Store.List()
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
		c.abort()
		w.WriteHeader(http.StatusNoContent)
	}))

	mux.HandleFunc("POST /api/chats/{id}/files", s.with(func(w http.ResponseWriter, r *http.Request, c *chat) { c.upload(w, r) }))

	mux.HandleFunc("GET /api/chats/{id}/files/{name}", s.with(func(w http.ResponseWriter, r *http.Request, c *chat) { c.serveImage(w, r) }))

	mux.HandleFunc("POST /api/chats/{id}/messages", s.with(s.sendMessage))

	mux.HandleFunc("POST /api/chats/{id}/approvals/{ask}", s.with(func(w http.ResponseWriter, r *http.Request, c *chat) {
		var in answer
		if !read(w, r, &in) {
			return
		}
		if err := c.answer(r.PathValue("ask"), in); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	mux.HandleFunc("DELETE /api/chats/{id}", s.with(func(w http.ResponseWriter, _ *http.Request, c *chat) {
		if err := s.remove(c); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	return mux
}

// LocalOnly protects a Server that listens on a port of this machine, where any program and any site
// open in a browser can reach it: they must not be able to spend your API key.
func LocalOnly(h http.Handler) http.Handler {
	return localOnly(http.NewCrossOriginProtection().Handler(h))
}

// localOnly refuses requests that don't address this machine. A site can point its own name at
// 127.0.0.1, and to the browser its page and this server are then one origin. With the bash tool
// that would let it run commands here.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := (&url.URL{Host: r.Host}).Hostname()
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "open this page at http://localhost", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request, c *chat) {
	var in struct {
		Text  string
		Files []string
	}
	if !read(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Text) == "" && len(in.Files) == 0 {
		http.Error(w, "the message is empty", http.StatusBadRequest)
		return
	}
	msg, err := c.userMessage(in.Text, in.Files)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	updates, err := c.begin(msg)
	if err != nil {
		fail(w, err)
		return
	}
	if updates == nil {
		// Queued. The page follows the reply in progress, which goes on to this message.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	defer c.unwatch(updates)
	// The run is not tied to this request: closing the page drops the updates, but the reply goes
	// on and is saved. A page that opens the conversation meanwhile joins it with watchChat.
	s.runs.Go(func() { c.send(s.ctx, msg) })
	if r.URL.Query().Get("wait") == "no" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	stream(w, r, updates)
}

// Watch is GET /api/chats/{id}/stream for an app that has a faster way to its page than HTTP: send gets
// the JSON of every update, until the reply is finished, ctx ends or send fails.
func (s *Server) Watch(ctx context.Context, id string, send func(json []byte) error) error {
	c, err := s.get(id)
	if err != nil {
		return err
	}
	now, updates := c.watch()
	defer c.unwatch(updates)
	return forward(ctx, send, updates, update{Type: "snapshot", Chat: &now})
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
	_ = forward(r.Context(), func(b []byte) error {
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return err
		}
		return out.Flush()
	}, updates, first...)
}

func forward(ctx context.Context, send func([]byte) error, updates <-chan update, first ...update) error {
	sendUpdate := func(u update) error {
		b, err := json.Marshal(u)
		if err != nil {
			b, _ = json.Marshal(update{Type: "error", Text: err.Error()})
		}
		return send(b)
	}
	for _, u := range first {
		if err := sendUpdate(u); err != nil {
			return err
		}
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case u, ok := <-updates:
			if !ok {
				return nil
			}
			if err := sendUpdate(u); err != nil {
				return err
			}
		}
	}
}

// with looks up the conversation named in the path.
func (s *Server) with(h func(http.ResponseWriter, *http.Request, *chat)) http.HandlerFunc {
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

// badRequest is an error the user can do something about.
type badRequest struct{ error }

func fail(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	var bad badRequest
	switch {
	case errors.Is(err, errNotFound):
		code = http.StatusNotFound
	case errors.Is(err, errBusy):
		code = http.StatusConflict
	case errors.Is(err, errUnknownModel), errors.As(err, &bad):
		code = http.StatusBadRequest
	}
	http.Error(w, err.Error(), code)
}
