package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
)

// echo answers with the model's id and how many messages it was sent.
func echo(_ context.Context, m provider.LanguageModel, req minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
	msg := minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopStop, Model: m.ModelID()}
	msg.Content = minyan.Parts{minyan.Text(m.ModelID() + " saw " + string(rune('0'+len(req.Messages))))}
	on(minyan.StreamEvent{Type: "start", Partial: &msg})
	on(minyan.StreamEvent{Type: "text_delta", Delta: msg.Text(), Partial: &msg})
	return msg
}

type client struct {
	t   *testing.T
	url string
}

func serve(t *testing.T, dir string, stream minyan.StreamFn) client {
	return serveWindow(t, dir, stream, 1000)
}

func serveWindow(t *testing.T, dir string, stream minyan.StreamFn, window int) client {
	ctx, cancel := context.WithCancel(context.Background())
	s := newChats(ctx, dir, stream, window)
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
	Messages  []minyan.Message
	Queued    []minyan.Message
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

func TestQueueAndStop(t *testing.T) {
	started := make(chan struct{}, 1)
	c := serve(t, t.TempDir(), func(ctx context.Context, _ provider.LanguageModel, req minyan.StreamRequest, _ func(minyan.StreamEvent)) minyan.Message {
		last := req.Messages[len(req.Messages)-1].Content
		if text := last[len(last)-1].Text; text != "hi" {
			return minyan.Assistant("re: " + text)
		}
		started <- struct{}{}
		<-ctx.Done()
		return minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopAborted, ErrorMessage: "aborted"}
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

	c.do("POST", path+"/messages", map[string]string{"text": "two"}, 202)
	c.do("POST", path+"/messages", map[string]string{"text": "three"}, 202)
	c.do("PUT", path+"/model", map[string]string{"model": models[1].ID}, 409)
	queued := c.chat("GET", path, nil).Queued
	if len(queued) != 2 || queued[0].Text() != "two" || queued[0].ID == "" {
		t.Fatalf("queued: %+v", queued)
	}

	// Stopping the reply goes on with what was queued.
	c.do("POST", path+"/stop", nil, 204)
	for c.chat("GET", path, nil).Running {
		time.Sleep(time.Millisecond)
	}
	got := c.chat("GET", path, nil)
	texts, last := []string{}, 0
	for i, m := range got.Messages[1:] { // after the model
		texts = append(texts, m.Text())
		if m.ID == queued[0].ID {
			last = i
		}
	}
	// "three" is picked up as the run for "two" starts, so one reply answers both.
	if s := strings.Join(texts, ","); s != "hi,,two,three,re: three" || last != 2 || len(got.Queued) != 0 {
		t.Fatalf("messages: %s, queued: %+v", s, got.Queued)
	}
}

// Messages keep arriving as replies end: each has to reach the model.
func TestNoQueuedMessageIsLost(t *testing.T) {
	c := serveWindow(t, t.TempDir(), echo, 200_000)
	path := "/chats/" + c.chat("POST", "/chats", map[string]string{"model": models[0].ID}).ID
	const n = 50
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			res, err := http.Post(c.url+path+"/messages", "application/json", strings.NewReader(fmt.Sprintf(`{"text":"%d"}`, i)))
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
		})
	}
	wg.Wait()
	for c.chat("GET", path, nil).Running {
		time.Sleep(time.Millisecond)
	}
	got := c.chat("GET", path, nil)
	sent := map[string]bool{}
	for _, m := range got.Messages {
		if m.Role == minyan.RoleUser {
			sent[m.Text()] = true
		}
	}
	if last := got.Messages[len(got.Messages)-1]; len(sent) != n || last.Role != minyan.RoleAssistant || len(got.Queued) != 0 {
		t.Fatalf("%d of %d sent, last from %s, queued: %+v", len(sent), n, last.Role, got.Queued)
	}
}

func TestJoinReplyInProgress(t *testing.T) {
	half, finish := make(chan struct{}), make(chan struct{})
	c := serve(t, t.TempDir(), func(_ context.Context, _ provider.LanguageModel, _ minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
		msg := minyan.Assistant("hello")
		on(minyan.StreamEvent{Type: "start", Partial: &msg})
		on(minyan.StreamEvent{Type: "thinking_delta", Delta: "hmm", Partial: &msg})
		on(minyan.StreamEvent{Type: "text_delta", Delta: "h", Partial: &msg})
		on(minyan.StreamEvent{Type: "text_delta", Delta: "el", Partial: &msg})
		close(half)
		<-finish
		on(minyan.StreamEvent{Type: "text_delta", Delta: "lo", Partial: &msg})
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
	ch := c.begin(minyan.User("hi"))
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
	if len(got.Messages) != 2 {
		t.Fatalf("messages: %+v", got.Messages)
	}
	// The model gets a result for the tool that never finished: user, assistant, result, user.
	if sse := string(c.do("POST", "/chats/x/messages", map[string]string{"text": "again"}, 200)); !strings.Contains(sse, "saw 4") {
		t.Fatalf("stream: %s", sse)
	}
	if msgs, _, err := readTranscript(file); err != nil || len(msgs) != 4 {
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

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	var sent []provider.Message
	open := "" // the path the model opens next
	stream := func(_ context.Context, _ provider.LanguageModel, req minyan.StreamRequest, _ func(minyan.StreamEvent)) minyan.Message {
		sent = req.Messages
		if open == "" {
			return minyan.Assistant("ok")
		}
		args, _ := json.Marshal(map[string]string{"path": open})
		open = ""
		m := minyan.Assistant("", provider.Part{Type: provider.PartToolCall, ToolCallID: "call", ToolName: "read", ToolInput: args})
		m.StopReason = minyan.StopToolUse
		return m
	}
	c := serveWindow(t, dir, stream, 200_000)
	id := c.chat("POST", "/chats", map[string]string{"model": models[0].ID}).ID
	path, folder := "/chats/"+id, filepath.Join(dir, "uploads", id)
	upload := func(name string, data []byte) string {
		t.Helper()
		res, err := http.Post(c.url+path+"/files?name="+url.QueryEscape(name), "", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct{ Name string }
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(folder, out.Name)); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("%s was not saved as %q: %v", name, out.Name, err)
		}
		return out.Name
	}
	send := func(want int, files ...string) string {
		t.Helper()
		return string(c.do("POST", path+"/messages", map[string]any{"files": files}, want))
	}
	last := func() []provider.Part { return sent[len(sent)-1].Content }
	png := []byte("\x89PNG\r\n\x1a\n...")
	img, pdf := upload("a #1.png", png), upload("a.pdf", []byte("%PDF-1.4 ... %%EOF"))
	text, page := upload("../../b.txt", []byte("one\ntwo")), upload("page.html", []byte("<script>"))

	// The message has paths, not contents.
	send(200, img, pdf, text)
	if len(sent) != 1 || len(last()) != 3 || !strings.Contains(last()[0].Text, filepath.Join(folder, img)) || strings.Contains(last()[2].Text, "two") {
		t.Fatalf("sent: %+v", sent)
	}
	if list := string(c.do("GET", "/chats", nil, 200)); !strings.Contains(list, `"title":"a #1.png a.pdf b.txt"`) {
		t.Fatalf("list: %s", list)
	}

	// What the model opens it sees, now and after a restart, but it is not in the transcript.
	open = filepath.Join(folder, img)
	send(200, img)
	if p := last(); len(p) != 2 || p[1].Type != provider.PartImage || p[1].URL != minyan.Image("image/png", png).URL {
		t.Fatalf("image: %+v", sent)
	}
	c = serveWindow(t, dir, stream, 200_000)
	open = filepath.Join(folder, pdf)
	send(200, pdf)
	if p := last(); len(p) != 2 || p[1].Type != provider.PartFile || p[1].MediaType != "application/pdf" {
		t.Fatalf("pdf: %+v", sent)
	}
	requests, _ := json.Marshal(sent)
	saved, _ := os.ReadFile(filepath.Join(dir, id+".jsonl"))
	if strings.Count(string(requests), ";base64,") != 2 || strings.Contains(string(saved), ";base64,") {
		t.Fatalf("sent: %s\nsaved: %s", requests, saved)
	}
	// A file that is gone doesn't fail the conversation.
	if err := os.Remove(filepath.Join(folder, pdf)); err != nil {
		t.Fatal(err)
	}
	send(200, text)
	if requests, _ = json.Marshal(sent); strings.Count(string(requests), ";base64,") != 1 || !strings.Contains(string(requests), "it was deleted") {
		t.Fatalf("sent: %s", requests)
	}

	// The page can load images, and nothing else.
	if got := c.do("GET", path+"/files/"+url.PathEscape(img), nil, 200); !bytes.Equal(got, png) {
		t.Fatalf("image: %q", got)
	}
	c.do("GET", path+"/files/"+page, nil, 404) // it would run as part of the page
	c.do("GET", path+"/files/..%2F..%2F"+id+".jsonl", nil, 404)
	send(400, "../../"+id+".jsonl")
	send(400, "00000000-missing.txt")
	send(400)

	// The read tool opens nothing outside the folder, nor what the provider would refuse.
	read := func(path string) (string, error) {
		args, _ := json.Marshal(map[string]string{"path": path})
		out, err := readTool(folder).Execute(context.Background(), "", args, nil)
		return minyan.Message{Content: out.Content}.Text(), err
	}
	if got, err := read(filepath.Join(folder, text)); err != nil || got != "one\ntwo" {
		t.Fatalf("read: %q, %v", got, err)
	}
	locked, zip := upload("locked.pdf", []byte("%PDF-1.4 /Encrypt %%EOF")), upload("a.zip", []byte("PK\x03\x04\x00\xff"))
	for _, p := range []string{"/etc/passwd", filepath.Join(dir, id+".jsonl"), "..", "~/.ssh/id_rsa", locked, zip} {
		if got, err := read(p); err == nil {
			t.Fatalf("read %s: %q", p, got)
		}
	}
}

func TestBash(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-secret")
	folder := filepath.Join(t.TempDir(), "uploads", "x") // not there until something needs it
	run := func(tool minyan.Tool, args map[string]string) string {
		t.Helper()
		b, _ := json.Marshal(args)
		out, err := tool.Execute(context.Background(), "", b, nil)
		if err != nil || out.IsError {
			t.Fatalf("%v: %+v, %v", args, out, err)
		}
		return minyan.Message{Content: out.Content}.Text()
	}
	if got := run(bashTool(folder), map[string]string{"command": `echo "key=$ANTHROPIC_API_KEY." | tee out.txt`}); strings.TrimSpace(got) != "key=." {
		t.Fatalf("bash: %q", got)
	}
	if got := run(readTool(folder), map[string]string{"path": filepath.Join(folder, "out.txt")}); strings.TrimSpace(got) != "key=." {
		t.Fatalf("read: %q", got)
	}
}

func TestRejects(t *testing.T) {
	c := serve(t, t.TempDir(), echo)
	for host, want := range map[string]int{"localhost:8080": 200, "[::1]:8080": 200, "evil.example:8080": 403} {
		req, _ := http.NewRequest("GET", c.url+"/models", nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("host %s: status %d, want %d", host, res.StatusCode, want)
		}
	}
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

// A message sent the moment the reply before it is done must be saved once.
func TestBackToBackMessages(t *testing.T) {
	s := newChats(context.Background(), t.TempDir(), echo, 1_000_000)
	for range 20 {
		c, err := s.create(models[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		for range 50 {
			msg := minyan.User("hi")
			updates := c.begin(msg)
			s.runs.Go(func() { c.send(s.ctx, msg) })
			for range updates { // until done
			}
		}
		s.wait()
		if err := c.file.Close(); err != nil {
			t.Fatal(err)
		}
		msgs, _, err := readTranscript(s.path(c.id))
		if err != nil || len(msgs) != 101 { // model, then 50 messages and replies
			t.Fatalf("%d messages saved, want 101: %v", len(msgs), err)
		}
	}
}
