package minyan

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
		_, err := a.Continue(context.Background())
		if err == nil {
			t.Fatal("the server's error was not returned")
		}
		return err.Error()
	}

	send(claude, User("look", Image("image/png", []byte("png")), File("a.pdf", "application/pdf", []byte("pdf"))))
	for _, want := range []string{`"look"`, `"image/png"`, `"cG5n"`, `"application/pdf"`, `"cGRm"`} {
		if !strings.Contains(body, want) {
			t.Errorf("claude request has no %s: %s", want, body)
		}
	}

	web := User("look", provider.Part{Type: provider.PartImage, URL: "https://example.com/a.png"})
	if err := send(claude, web); body != "" || !strings.Contains(err, "minyan.Image") {
		t.Errorf("claude, web address: error %q, request %s", err, body)
	}
	if err := send(claude, User("", Image("image/png", nil))); body != "" || !strings.Contains(err, "minyan.Image") {
		t.Errorf("claude, empty image: error %q, request %s", err, body)
	}
	if send(gpt, web); !strings.Contains(body, "https://example.com/a.png") {
		t.Errorf("openai request: %s", body)
	}
}

func TestToolResultFiles(t *testing.T) {
	call := func(id string) provider.Part {
		return provider.Part{Type: provider.PartToolCall, ToolCallID: id, ToolName: "read"}
	}
	result := func(id string, parts ...provider.Part) Message {
		return Message{Role: RoleToolResult, ToolCallID: id, ToolName: "read", Content: parts}
	}
	msgs := []Message{
		User("look"), Assistant("", call("a"), call("b")),
		result("a", Text("an image"), Image("image/png", []byte("png"))),
		result("b", Text("a pdf"), File("b.pdf", "application/pdf", []byte("pdf"))),
		Assistant("nice"), User("thanks"),
	}
	roles := func(cfg LoopConfig) (s string) {
		for _, m := range cfg.withDefaults().ConvertToLLM(msgs) {
			s += string(m.Role) + " "
		}
		return s
	}
	if got := roles(LoopConfig{}); got != "user assistant tool assistant user " {
		t.Fatalf("off: %s", got)
	}
	// The model hears about what it doesn't get, and only then.
	if got := DefaultConvertToLLM(msgs)[2].Content[0].ToolOutput; got != "an image\n[image/png: you cannot see it]" {
		t.Fatalf("off: %q", got)
	}
	if got := ConvertWithFiles(msgs)[2].Content[0].ToolOutput; got != "an image" {
		t.Fatalf("on: %q", got)
	}
	// Both results come first, then both files.
	if got := roles(LoopConfig{ToolResultFiles: true}); got != "user assistant tool user assistant user " {
		t.Fatalf("on: %s", got)
	}
	files := ConvertWithFiles(msgs)[3].Content
	if len(files) != 4 || files[1].Type != provider.PartImage || files[2].Text != "From the read tool: b.pdf" || files[3].Type != provider.PartFile {
		t.Fatalf("files: %+v", files)
	}
}
