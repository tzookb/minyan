package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/tzookb/minyan"
	"github.com/tzookb/minyan/apps/chat"
	"github.com/zalando/go-keyring"
)

func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}

type client struct {
	t *testing.T
	*App
	opened []string
}

func open(t *testing.T, dir string) *client {
	t.Helper()
	c := &client{t: t}
	a, err := Open(Options{Dir: dir, OpenURL: func(u string) error { c.opened = append(c.opened, u); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	c.App = a
	t.Cleanup(func() { _ = a.Close() })
	return c
}

func (c *client) do(method, path string, body any, want int) string {
	c.t.Helper()
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	c.ServeHTTP(w, httptest.NewRequest(method, "/api"+path, strings.NewReader(string(b))))
	if w.Code != want {
		c.t.Fatalf("%s %s: status %d, want %d: %s", method, path, w.Code, want, w.Body)
	}
	return w.Body.String()
}

type object = map[string]any

func TestStore(t *testing.T) {
	name := "a b#c%3f?.db" // none of it may be read as a part of the URL
	if runtime.GOOS == "windows" {
		name = strings.ReplaceAll(name, "?", "") // not allowed in file names
	}
	path := filepath.Join(t.TempDir(), name)
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	first := minyan.Message{ID: "0", Role: minyan.RoleCustom, CustomType: "model_change", Data: "x", Timestamp: 1}
	for i, id := range []string{"empty", "a", "b"} {
		if err := db.Create(id, first); err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			for n := range 12 { // more than 9: the order is by number, not by text
				m := minyan.User(fmt.Sprintf("%s  %d", id, n))
				m.Timestamp = int64(10*i + n)
				if err := db.Append(id, m); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err := db.Create("a", first); err == nil {
		t.Fatal("a second conversation with the same id")
	}
	if err := db.Append("nope", first); !errors.Is(err, chat.ErrNotFound) {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}

	if db, err = OpenDB(path); err != nil {
		t.Fatal(err)
	}
	list, err := db.List()
	if want := []chat.Summary{{ID: "b", Title: "b 0", Updated: 31}, {ID: "a", Title: "a 0", Updated: 21}}; err != nil || !reflect.DeepEqual(list, want) {
		t.Fatalf("list: %+v, %v", list, err)
	}
	msgs, err := db.Load("a")
	if err != nil || len(msgs) != 13 || !reflect.DeepEqual(msgs[0], first) || msgs[11].Text() != "a  10" {
		t.Fatalf("load: %+v, %v", msgs, err)
	}
	if err := db.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Load("a"); !errors.Is(err, chat.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := db.db.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := OpenDB(path); err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Fatalf("a file of a newer version: %v", err)
	}
}

func TestVendors(t *testing.T) {
	seen := map[string]bool{}
	for _, vd := range vendors {
		if seen[vd.ID] {
			t.Errorf("%s is there twice", vd.ID)
		}
		seen[vd.ID] = true
		v := values{}
		for _, f := range vd.Fields {
			v[f.ID] = "x"
		}
		if m := vd.model("some-model", v); m == nil || m.ModelID() != "some-model" {
			t.Errorf("%s: %v", vd.ID, m)
		}
		if vd.list != nil {
			if u, _ := vd.list(v); !strings.HasPrefix(u, "http") {
				t.Errorf("%s lists at %s", vd.ID, u)
			}
		}
	}
	for in, want := range map[string]string{
		"localhost:11434": "http://localhost:11434/v1", " http://localhost:1234/ ": "http://localhost:1234/v1",
		"https://x.example/api/v3": "https://x.example/api/v3", "http://a/v1/chat/completions": "http://a/v1",
	} {
		if got := localBase(in); got != want {
			t.Errorf("localBase(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string][]listed{
		`{"data":[{"id":"b","context_length":10},{"id":"a","display_name":"A"},{"id":"b"}]}`:                                                                                                        {{"a", "A", 0}, {"b", "b", 10}},
		`{"models":[{"name":"models/g","displayName":"G","inputTokenLimit":5,"supportedGenerationMethods":["generateContent"]},{"name":"models/e","supportedGenerationMethods":["embedContent"]}]}`: {{"g", "G", 5}},
		`[{"id":"t","context_length":7}]`: {{"t", "t", 7}},
		`{"data":[]}`:                     {},
	} {
		if got, err := parseModels([]byte(in)); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", in, got, err)
		}
	}
	if _, err := parseModels([]byte("<html>")); err == nil {
		t.Error("a web page is not a list of models")
	}
}

// localServer is a model server that calls the tool the user names, and then repeats its result.
func localServer(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = io.WriteString(w, `{"data":[{"id":"tiny"},{"id":"big"}]}`)
			return
		}
		var body struct {
			Messages []struct {
				Role    string
				Content any
			}
			Tools []any
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		last := body.Messages[len(body.Messages)-1]
		w.Header().Set("Content-Type", "text/event-stream")
		delta := object{"content": fmt.Sprintf("%v (%d tools)", last.Content, len(body.Tools))}
		if name, ok := strings.CutPrefix(fmt.Sprint(last.Content), "call "); ok && last.Role == "user" {
			delta = object{"tool_calls": []object{{"index": 0, "id": "c", "type": "function", "function": object{"name": name, "arguments": `{"text":"boo"}`}}}}
		}
		b, _ := json.Marshal(object{"choices": []object{{"index": 0, "delta": delta, "finish_reason": "stop"}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", b)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestApp(t *testing.T) {
	dir, url := t.TempDir(), localServer(t)
	c := open(t, dir)
	if got := c.do("GET", "/models", nil, 200); strings.TrimSpace(got) != "[]" {
		t.Fatalf("models before any connection: %s", got)
	}

	// Two connections. A key goes in and never comes out.
	c.do("POST", "/connections", object{"vendor": "openai", "values": object{"key": "sk-secret"}}, 200)
	c.do("POST", "/connections", object{"vendor": "local", "name": "Ollama", "values": object{"url": url, "window": "16000"}}, 200)
	if got := c.do("GET", "/connections/local/models", nil, 200); !strings.Contains(got, `"id":"tiny"`) {
		t.Fatalf("offered: %s", got)
	}
	c.do("PUT", "/connections/local", object{"models": []object{{"id": "tiny", "name": "Tiny"}}}, 200)
	got := c.do("PUT", "/connections/openai", object{"models": []object{{"id": "org/gpt", "name": "GPT"}}}, 200)
	if strings.Contains(got, "sk-secret") || !strings.Contains(got, `"saved":{"key":true}`) {
		t.Fatalf("settings: %s", got)
	}
	c.do("PUT", "/settings", object{"default": "local/tiny", "instructions": "Be brief."}, 200)
	if got := c.do("GET", "/models", nil, 200); !strings.HasPrefix(got, `[{"id":"local/tiny","name":"Tiny","group":"Ollama"},{"id":"openai/org/gpt"`) {
		t.Fatalf("models: %s", got)
	}

	// Without its key a model says what to do.
	c.do("PUT", "/connections/openai", object{"values": object{"key": ""}}, 200)
	path := "/chats/" + newChat(c, "openai/org/gpt")
	if got := c.do("POST", path+"/messages", object{"text": "hi"}, 400); !strings.Contains(got, "OpenAI has no API key yet") {
		t.Fatalf("error: %s", got)
	}
	c.do("PUT", path+"/model", object{"model": "local/tiny"}, 200)
	if got := c.do("POST", path+"/messages", object{"text": "hi"}, 200); !strings.Contains(got, "hi (1 tools)") { // read
		t.Fatalf("reply: %s", got)
	}

	// Everything is there after a restart.
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c = open(t, dir)
	if got := c.do("GET", path, nil, 200); !strings.Contains(got, "hi (1 tools)") || !strings.Contains(got, `"window":16000`) {
		t.Fatalf("chat: %s", got)
	}

	for u, want := range map[string]int{"https://example.com": 204, "file:///etc/passwd": 400, "javascript:alert(1)": 400, "calculator:": 400} {
		c.do("POST", "/open", object{"url": u}, want)
	}
	if !slices.Equal(c.opened, []string{"https://example.com"}) {
		t.Fatalf("opened %v", c.opened)
	}
	c.do("DELETE", "/connections/local", nil, 200)
	c.do("DELETE", "/connections/local", nil, 404)
}

func newChat(c *client, model string) string {
	c.t.Helper()
	var out struct{ ID string }
	if err := json.Unmarshal([]byte(c.do("POST", "/chats", object{"model": model}, 200)), &out); err != nil {
		c.t.Fatal(err)
	}
	return out.ID
}

func mcpServer(t *testing.T, tools int) (string, *int) {
	calls := 0
	s := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	type args struct {
		Text string `json:"text"`
	}
	for i := range tools {
		name := "echo"
		if i > 0 {
			name = fmt.Sprintf("echo_%02d", i)
		}
		sdk.AddTool(s, &sdk.Tool{Name: name, Description: "Echo"}, func(_ context.Context, _ *sdk.CallToolRequest, a args) (*sdk.CallToolResult, any, error) {
			calls++
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "echo: " + a.Text}}}, nil, nil
		})
	}
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t0ken" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &calls
}

func (c *client) waitFor(text string) string {
	c.t.Helper()
	for range 1000 {
		if got := c.do("GET", "/settings", nil, 200); strings.Contains(got, text) {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	c.t.Fatalf("never saw %s in %s", text, c.do("GET", "/settings", nil, 200))
	return ""
}

func TestMCP(t *testing.T) {
	c := open(t, t.TempDir())
	model := localServer(t)
	url, calls := mcpServer(t, 1)
	c.do("POST", "/connections", object{"vendor": "local", "values": object{"url": model}}, 200)
	c.do("PUT", "/connections/local", object{"models": []object{{"id": "tiny", "name": "Tiny"}}}, 200)

	c.do("POST", "/servers", object{"name": "My server", "url": url, "secret": "Authorization: Bearer wrong"}, 200)
	c.waitFor(`"state":"failed"`)
	if got := c.do("PUT", "/servers/my-server", object{"secret": "Authorization: Bearer t0ken"}, 200); strings.Contains(got, "t0ken") {
		t.Fatalf("settings: %s", got)
	}
	c.waitFor(`"tools":["My_server__echo"]`)
	c.do("POST", "/servers", object{"name": "my server", "command": "x"}, 400)
	c.do("POST", "/servers", object{"name": "b", "command": `"x`}, 400)
	c.do("POST", "/servers", object{"name": "b", "url": "ftp://x"}, 400)

	// The tool runs once the user allows it, and then without asking.
	path := "/chats/" + newChat(c, "local/tiny")
	send := func() string {
		c.do("POST", path+"/messages?wait=no", object{"text": "call My_server__echo"}, 202)
		for {
			got := c.do("GET", path, nil, 200)
			if !strings.Contains(got, `"running":true`) || strings.Contains(got, `"tool":"My_server__echo"`) {
				return got
			}
			time.Sleep(time.Millisecond)
		}
	}
	got := send()
	if !strings.Contains(got, `"asking":[{"id":"1","tool":"My_server__echo","args":{"text":"boo"}}]`) || *calls != 0 {
		t.Fatalf("chat: %s, %d calls", got, *calls)
	}
	c.do("POST", path+"/approvals/1", object{"allow": true, "always": true}, 204)
	c.Chat.Wait()
	if got := c.do("GET", path, nil, 200); !strings.Contains(got, "echo: boo (2 tools)") || *calls != 1 {
		t.Fatalf("chat: %s, %d calls", got, *calls)
	}
	if send(); *calls != 2 {
		t.Fatalf("%d calls", *calls)
	}

	// Another address may be another program: ask again.
	other, _ := mcpServer(t, few+1)
	if got := c.do("PUT", "/servers/my-server", object{"url": other}, 200); !strings.Contains(got, `"allowed":[]`) {
		t.Fatalf("settings: %s", got)
	}
	c.waitFor("My_server__echo_01")
	// So many tools are searched, except by local models.
	deferred := func(id string) (n int) {
		for _, tool := range c.agent(chat.Chat{Model: chat.Model{ID: id}}).Tools {
			if tool.Deferred {
				n++
			}
		}
		return n
	}
	if l, o := deferred("local/tiny"), deferred("openai/x"); l != 0 || o != few+1 {
		t.Fatalf("deferred: %d local, %d other", l, o)
	}
	c.do("PUT", "/servers/my-server", object{"off": true}, 200)
	if n := len(c.agent(chat.Chat{}).Tools); n != 0 {
		t.Fatalf("%d tools of a server that is off", n)
	}
	c.do("DELETE", "/servers/my-server", nil, 200)
}

func TestShellAsksEveryTime(t *testing.T) {
	c := open(t, t.TempDir())
	has := func() bool {
		return slices.ContainsFunc(c.agent(chat.Chat{Folder: t.TempDir()}).Tools, func(tool minyan.Tool) bool { return tool.Name == shellTool })
	}
	if has() {
		t.Fatal("commands are on by default")
	}
	c.do("PUT", "/settings", object{"shell": true}, 200)
	if err := c.AlwaysAllow(shellTool); err != nil {
		t.Fatal(err)
	}
	if !has() || !c.NeedsApproval(shellTool) || c.NeedsApproval("read") || !c.NeedsApproval("anything") {
		t.Fatal("wrong approvals")
	}
}

func TestNoTools(t *testing.T) {
	c := open(t, t.TempDir())
	c.do("POST", "/connections", object{"vendor": "local", "values": object{"url": "x"}}, 200)
	c.do("PUT", "/connections/local", object{"models": []object{{"id": "a/b"}, {"id": "c"}}}, 200)
	c.noTools("local", "a/b")
	if m := c.settings().Connections[0].Models; !m[0].NoTools || m[1].NoTools {
		t.Fatalf("%+v", m)
	}
}

func TestKeysInFile(t *testing.T) {
	keyring.MockInitWithError(errors.New("no keychain"))
	defer keyring.MockInit()
	file := filepath.Join(t.TempDir(), "keys.json")
	k := OpenKeys(file)
	if err := errors.Join(k.Set("a", "1"), k.Set("b", "2"), k.Set("b", "")); err != nil || k.Place() != "file" {
		t.Fatalf("%s, %v", k.Place(), err)
	}
	k = OpenKeys(file)
	a, err1 := k.Get("a")
	b, err2 := k.Get("b")
	if a != "1" || b != "" || err1 != nil || err2 != nil {
		t.Fatalf("%q %q %v %v", a, b, err1, err2)
	}
}

func TestSplitCommand(t *testing.T) {
	home, _ := os.UserHomeDir()
	got, err := splitCommand(`npx -y "@a/b c" ~/x --e='' a~`)
	if want := []string{"npx", "-y", "@a/b c", filepath.Join(home, "x"), "--e=", "a~"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("%q, %v", got, err)
	}
	if got, err := splitCommand(`a "" b`); err != nil || len(got) != 3 {
		t.Fatalf("%q, %v", got, err)
	}
}
