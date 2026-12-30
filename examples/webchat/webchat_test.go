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
	msg.Content = agent.Parts{agent.Text(m.ModelID() + " saw " + string(rune('0'+len(req.Messages))))}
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
	s := newChats(ctx, dir, stream, 1000)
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

func TestJoinReplyInProgress(t *testing.T) {
	half, finish := make(chan struct{}), make(chan struct{})
	c := serve(t, t.TempDir(), func(_ context.Context, _ provider.LanguageModel, _ agent.StreamRequest, on func(agent.StreamEvent)) agent.Message {
		msg := agent.AssistantText("hello")
		on(agent.StreamEvent{Type: "start", Partial: &msg})
		on(agent.StreamEvent{Type: "thinking_delta", Delta: "hmm", Partial: &msg})
		on(agent.StreamEvent{Type: "text_delta", Delta: "h", Partial: &msg})
		on(agent.StreamEvent{Type: "text_delta", Delta: "el", Partial: &msg})
		close(half)
		<-finish
		on(agent.StreamEvent{Type: "text_delta", Delta: "lo", Partial: &msg})
		return msg
	})
	path := "/chats/" + c.chat("POST", "/chats", map[string]string{"model": models[0].ID}).ID

	ctx, reload := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", c.url+path+"/messages", strings.NewReader(`{"text":"hi"}`))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	<-half
	reload()
	res.Body.Close()

	// Two pages join in the middle: each gets what was written so far, then the rest, once.
	var pages []*http.Response
	for range 2 {
		res, err := http.Get(c.url + path + "/stream")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		pages = append(pages, res)
	}
	close(finish)
	for _, res := range pages {
		b, _ := io.ReadAll(res.Body)
		events := strings.Split(strings.TrimSpace(string(b)), "\n\n")
		if len(events) != 4 || !strings.Contains(events[0], `"running":true`) ||
			!strings.Contains(events[0], `"live":[{"type":"reasoning","text":"hmm"},{"type":"text","text":"hel"}]`) ||
			events[1] != `data: {"type":"text","text":"lo"}` || !strings.Contains(events[2], `"type":"message"`) ||
			events[3] != `data: {"type":"done"}` {
			t.Fatalf("joined stream:\n%s", b)
		}
	}

	// With no reply in progress the stream is the conversation and nothing else.
	idle := string(c.do("GET", path+"/stream", nil, 200))
	if strings.Count(idle, "data: ") != 1 || !strings.Contains(idle, `"running":false`) || !strings.Contains(idle, `"live":[]`) {
		t.Fatalf("idle stream: %s", idle)
	}
}

func TestSlowPageIsDropped(t *testing.T) {
	c := &chat{watchers: map[chan update]struct{}{}}
	ch, err := c.begin()
	if err != nil {
		t.Fatal(err)
	}
	for range cap(ch) + 1 { // nobody reads: this must not block
		c.emit(update{Type: "text", Text: "x"})
	}
	if len(c.watchers) != 0 || len(c.live[0].Text) != cap(ch)+1 {
		t.Fatalf("%d watchers, %d live", len(c.watchers), len(c.live[0].Text))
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

func TestCompaction(t *testing.T) {
	dir := t.TempDir()
	c := serve(t, dir, echo)
	path := "/chats/" + c.chat("POST", "/chats", map[string]string{"model": models[0].ID}).ID
	big := map[string]string{"text": strings.Repeat("word ", 300)} // about 375 tokens
	c.do("POST", path+"/messages", big, 200)
	sse := string(c.do("POST", path+"/messages", big, 200))
	if !strings.Contains(sse, `{"type":"compacting"}`) || !strings.Contains(sse, `"customType":"compaction"`) {
		t.Fatalf("stream: %s", sse)
	}

	// Reopened, the page has every message and the model has the summary, the last exchange and
	// the new message.
	c = serve(t, dir, echo)
	got := c.chat("GET", path, nil).Messages
	if len(got) != 6 { // model, user, assistant, user, compaction, assistant
		t.Fatalf("messages: %+v", got)
	}
	for i, m := range got {
		if m.ID == "" || i > 0 && m.ParentID != got[i-1].ID {
			t.Fatalf("message %d: id %q parent %q", i, m.ID, m.ParentID)
		}
	}
	sse = string(c.do("POST", path+"/messages", map[string]string{"text": "hi"}, 200))
	if !strings.Contains(sse, "saw 4") {
		t.Fatalf("stream: %s", sse)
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
