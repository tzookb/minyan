package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/openai"
)

func TestAttachments(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		http.Error(w, `{"error":{"message":"stop here"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	claude := anthropic.Chat("claude-x", anthropic.WithAPIKey("k"), anthropic.WithBaseURL(srv.URL))
	gpt := openai.Chat("gpt-x", openai.WithAPIKey("k"), openai.WithBaseURL(srv.URL))
	send := func(m provider.LanguageModel, msg Message) string {
		body = ""
		a := New(Options{Model: m, Messages: reload(t, []Message{msg})})
		if err := a.Continue(context.Background()); err != nil {
			t.Fatal(err)
		}
		return a.LastError()
	}

	send(claude, User(Text("look"), Image("image/png", []byte("png")), File("a.pdf", "application/pdf", []byte("pdf"))))
	for _, want := range []string{`"look"`, `"image/png"`, `"cG5n"`, `"application/pdf"`, `"cGRm"`} {
		if !strings.Contains(body, want) {
			t.Errorf("claude request has no %s: %s", want, body)
		}
	}

	web := User(Text("look"), provider.Part{Type: provider.PartImage, URL: "https://example.com/a.png"})
	if err := send(claude, web); body != "" || !strings.Contains(err, "agent.Image") {
		t.Errorf("claude, web address: error %q, request %s", err, body)
	}
	if err := send(claude, User(Image("image/png", nil))); body != "" || !strings.Contains(err, "agent.Image") {
		t.Errorf("claude, empty image: error %q, request %s", err, body)
	}
	if send(gpt, web); !strings.Contains(body, "https://example.com/a.png") {
		t.Errorf("openai request: %s", body)
	}
}
