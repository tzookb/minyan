package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tzookb/pi-go/agent"
	"github.com/zendev-sh/goai/provider"
)

// echo answers with the model's id and how many messages it was sent.
func echo(_ context.Context, m provider.LanguageModel, req agent.StreamRequest, on func(agent.StreamEvent)) agent.Message {
	msg := agent.Message{Role: agent.RoleAssistant, StopReason: agent.StopStop, Model: m.ModelID()}
	msg.Content = agent.UserText(m.ModelID() + " saw " + string(rune('0'+len(req.Messages)))).Content
	on(agent.StreamEvent{Type: "start", Partial: &msg})
	on(agent.StreamEvent{Type: "text_delta", Delta: msg.Text(), Partial: &msg})
	return msg
}

type client struct {
	t   *testing.T
	url string
}

func serve(t *testing.T, dir string, stream agent.StreamFn) client {
	ctx, cancel := context.WithCancel(context.Background())
	s := newChats(ctx, dir, stream)
	srv := httptest.NewServer(newServer(s))
	t.Cleanup(func() { cancel(); srv.Close(); s.wait() })
	return client{t, srv.URL + "/api"}
}

func (c client) do(method, path string, body any, want int) []byte {
	c.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, c.url+path, bytes.NewReader(b))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		c.t.Fatalf("%s %s: status %d, want %d: %s", method, path, res.StatusCode, want, out)
	}
	return out
}

type chatReply struct {
	ID, Model string
	Running   bool
	Messages  []agent.Message
}

func (c client) chat(method, path string, body any) (out chatReply) {
	c.t.Helper()
	if err := json.Unmarshal(c.do(method, path, body, 200), &out); err != nil {
		c.t.Fatal(err)
	}
	return out
}

func TestChangeModelAndReopen(t *testing.T) {
	dir := t.TempDir()
	c := serve(t, dir, echo)
	opus, haiku := "claude-opus-5-6", "claude-haiku-5-5"

	id := c.chat("POST", "/chats", map[string]string{"model": opus}).ID
	sse := string(c.do("POST", "/chats/"+id+"/messages", map[string]string{"text": "hi"}, 200))
	if !strings.Contains(sse, `{"type":"text","text":"claude-opus-5-6 saw 1"}`) || !strings.HasSuffix(sse, "data: {\"type\":\"done\"}\n\n") {
		t.Fatalf("stream: %s", sse)
	}
	c.do("PUT", "/chats/"+id+"/model", map[string]string{"model": haiku}, 200)
	c.do("PUT", "/chats/"+id+"/model", map[string]string{"model": "nope"}, 400)

	// A new server on the same folder: the model and the history are back, and the changes of
	// model are not sent to the model (3 messages: user, assistant, user).
	c = serve(t, dir, echo)
	if got := c.chat("GET", "/chats/"+id, nil); got.Model != haiku || len(got.Messages) != 4 {
		t.Fatalf("reopened: %+v", got)
	}
	sse = string(c.do("POST", "/chats/"+id+"/messages", map[string]string{"text": "again"}, 200))
	if !strings.Contains(sse, "claude-haiku-5-5 saw 3") {
		t.Fatalf("stream: %s", sse)
	}
	if list := string(c.do("GET", "/chats", nil, 200)); !strings.Contains(list, `"title":"hi"`) {
		t.Fatalf("list: %s", list)
	}
}

func TestBusyAndStop(t *testing.T) {
	started := make(chan struct{})
	c := serve(t, t.TempDir(), func(ctx context.Context, _ provider.LanguageModel, _ agent.StreamRequest, _ func(agent.StreamEvent)) agent.Message {
		close(started)
		<-ctx.Done()
		return agent.Message{Role: agent.RoleAssistant, StopReason: agent.StopAborted, ErrorMessage: "aborted"}
	})
	path := "/chats/" + c.chat("POST", "/chats", map[string]string{"model": models[0].ID}).ID

	// Close the first request while the reply is in progress: the run goes on without it.
	ctx, hangUp := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", c.url+path+"/messages", strings.NewReader(`{"text":"hi"}`))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	hangUp()
	res.Body.Close()

	c.do("POST", path+"/messages", map[string]string{"text": "two"}, 409)
	c.do("PUT", path+"/model", map[string]string{"model": models[1].ID}, 409)
	c.do("POST", path+"/stop", nil, 204)
	for c.chat("GET", path, nil).Running {
	}
	if got := c.chat("GET", path, nil); len(got.Messages) != 3 {
		t.Fatalf("messages: %+v", got.Messages)
	}
}

func TestOpenAfterCrash(t *testing.T) {
	// The process died while a tool ran, and in the middle of writing a line.
	dir := t.TempDir()
	saved := `{"role":"user","content":[{"type":"text","text":"hi"}],"timestamp":1}
{"role":"assistant","content":[{"type":"tool-call","toolCallId":"a","toolName":"get_time","toolInput":{}}],"stopReason":"toolUse","timestamp":2}
{"role":"toolRes`
	file := filepath.Join(dir, "x.jsonl")
	if err := os.WriteFile(file, []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	c := serve(t, dir, echo)
	got := c.chat("GET", "/chats/x", nil)
	if len(got.Messages) != 3 || got.Messages[2].ToolCallID != "a" || !got.Messages[2].IsError {
		t.Fatalf("messages: %+v", got.Messages)
	}
	if msgs, _, err := readTranscript(file); err != nil || len(msgs) != 3 {
		t.Fatalf("file: %d messages, %v", len(msgs), err)
	}
}

func TestRejects(t *testing.T) {
	c := serve(t, t.TempDir(), echo)
	c.do("GET", "/chats/..%2Fsecret", nil, 404)
	c.do("GET", "/chats/missing", nil, 404)
	req, _ := http.NewRequest("POST", c.url+"/chats", strings.NewReader(`{"model":"claude-opus-5-6"}`))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site request: status %d", res.StatusCode)
	}
}
