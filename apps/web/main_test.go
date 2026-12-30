package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tzookb/minyan/apps/chat"
)

func TestApp(t *testing.T) {
	seen := map[string]bool{}
	for _, tool := range agent(chat.Chat{Folder: t.TempDir()}).Tools {
		if seen[tool.Name] {
			t.Fatalf("two tools called %s", tool.Name)
		}
		seen[tool.Name] = true
	}
	list := models(1000)
	s := chat.New(context.Background(), chat.Options{
		Store: chat.Files(t.TempDir()), Models: func() []chat.Model { return list }, Agent: agent,
	})
	for path, want := range map[string]string{"/": "<title>", "/api/models": `"id":"claude-haiku-5-5"`} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
		}
	}
	for _, m := range list {
		if _, err := m.New(); err != nil {
			t.Fatal(err)
		}
	}
}
