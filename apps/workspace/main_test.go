package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tzookb/minyan"
)

func start(t *testing.T, file string) (*server, string) {
	t.Helper()
	s, err := newServer(demoModel(0), file)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	return s, srv.URL
}

func post(t *testing.T, url string, body any) *http.Response {
	t.Helper()
	b, _ := json.Marshal(body)
	res, err := http.Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

// ask prompts a session and returns the events that came back. Like the page, it says how each view
// turned out: with the given problems.
func ask(t *testing.T, url, session, text string, problems ...string) (events []map[string]json.RawMessage) {
	t.Helper()
	res := post(t, url+"/api/sessions/"+session+"/prompt", map[string]string{"text": text})
	lines := bufio.NewScanner(res.Body)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		var e map[string]json.RawMessage
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
		var views []view
		if json.Unmarshal(e["views"], &views) == nil {
			for _, v := range views {
				post(t, url+"/api/sessions/"+session+"/check", map[string]any{"version": v.Version, "problems": problems})
			}
		}
	}
	return events
}

// last returns the value of the last event with the given key, and how many there were.
func last[T any](t *testing.T, events []map[string]json.RawMessage, key string) (v T, n int) {
	t.Helper()
	for _, e := range events {
		if raw, ok := e[key]; ok {
			n++
			v = *new(T)
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
		}
	}
	return v, n
}

func TestSuggestions(t *testing.T) {
	s, url := start(t, "")
	for _, ses := range s.sessions {
		for _, q := range ses.Suggestions {
			events := ask(t, url, ses.ID, q)
			if _, done := last[bool](t, events, "done"); done != 1 {
				t.Errorf("%s: did not finish: %v", q, events)
			}
			if st, _ := last[step](t, events, "step"); st.Status != "done" {
				t.Errorf("%s: ended in %+v", q, st)
			}
		}
	}
}

// A view arrives line by line while it is written, and holds no data.
func TestViewIsWrittenLineByLine(t *testing.T) {
	_, url := start(t, "")
	events := ask(t, url, "business", askBuyers)
	want := demoReplies[askBuyers].args.(showArgs).Program
	draft, drafts := last[view](t, events, "draft")
	if drafts != strings.Count(want, "\n") || draft.Title != "Waterfront buyers" || !strings.HasPrefix(want, draft.Program) {
		t.Errorf("%d drafts, the last is %+v", drafts, draft)
	}
	views, _ := last[[]view](t, events, "views")
	if len(views) != 1 || views[0].Program != want || strings.Contains(views[0].Program, "Lena") {
		t.Errorf("got %+v", views)
	}
}

// What the page finds wrong with a view is the error of the tool call, so that the model can fix it.
func TestModelHearsAboutMistakes(t *testing.T) {
	s, url := start(t, "")
	events := ask(t, url, "business", askBuyers, `Unknown component "Tabel"`)
	if st, _ := last[step](t, events, "step"); st.Status != "error" {
		t.Errorf("the step ended in %+v", st)
	}
	for _, m := range s.sessions[0].agent.Messages() {
		if m.Role == minyan.RoleToolResult {
			if b, _ := json.Marshal(m); !m.IsError || !strings.Contains(string(b), "Tabel") {
				t.Errorf("the model got %s", b)
			}
		}
	}
}

func TestViewWithoutAPageToCheckIt(t *testing.T) {
	s, _ := start(t, "")
	s.checkTime = time.Millisecond
	if _, err := s.sessions[0].agent.Prompt(t.Context(), askBuyers); err != nil {
		t.Fatal(err)
	}
	if len(s.checking) != 0 {
		t.Error("still waiting for a check")
	}
}

// After a restart the same views are there, and their queries find the records of that day.
func TestSavedViewsGetFreshData(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sub", "workspace.json")
	_, url := start(t, file)
	ask(t, url, "business", askBuyers)
	ask(t, url, "business", askBudget)

	s, url := start(t, file)
	s.db.now = func() time.Time { return time.Now().AddDate(0, 0, 7) }
	res, err := http.Get(url + "/api/sessions/business")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var ses struct {
		Chat  []map[string]any
		Views []view
	}
	if err := json.NewDecoder(res.Body).Decode(&ses); err != nil || len(ses.Views) != 1 || len(ses.Chat) != 6 {
		t.Fatalf("got %+v, %v", ses, err)
	}

	var found result
	q := query{Source: "customers", SortBy: "budget", Desc: true}
	if err := json.NewDecoder(post(t, url+"/api/sessions/business/records", q).Body).Decode(&found); err != nil {
		t.Fatal(err)
	}
	if r := found.Rows[0]; r["id"] != "halls" || r["budget"] != 2.6e6 || r["days_since_contact"] != 8.0 {
		t.Errorf("a week later the first is %v", r)
	}
	// Today moves too: the task of tomorrow is overdue by then.
	overdue, err := s.db.run(query{Source: "tasks", Where: []condition{{"due", "lt", "today"}}}, "deal:palmetto")
	if err != nil || len(overdue.Rows) != 2 {
		t.Errorf("overdue: %v, %v", overdue.Rows, err)
	}
}

func TestSessionOnlyReachesItsRecords(t *testing.T) {
	db := sampleData(time.Now)
	found, err := db.run(query{Source: "customers"}, "customer:halls")
	if err != nil || len(found.Rows) != 1 || found.Rows[0]["id"] != "halls" {
		t.Errorf("got %v, %v", found, err)
	}
	err = db.update(updateArgs{Source: "customers", ID: "fischer", Field: "budget", Value: "1"}, "customer:halls")
	if err == nil {
		t.Error("changed a record of another customer")
	}
}

func TestQueryMistakesAreExplained(t *testing.T) {
	_, url := start(t, "")
	for body, want := range map[string]string{
		`{"source":"people"}`:                      "/source: must be one of [customers listings deals tasks]",
		`{"source":"customers","sort_by":"phone"}`: `customers has no field "phone"; it has name, stage`,
		`{"source":"customers","where":[{"field":"budget","op":"gt","value":"a lot"}]}`: `budget is a number, not "a lot"`,
		`{"source":"tasks","where":[{"field":"due","op":"lt","value":"today+x"}]}`:      `due is a date such as 2027-01-31 or today+7, not "today+x"`,
	} {
		res := post(t, url+"/api/sessions/business/records", json.RawMessage(body))
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != 400 || !strings.Contains(string(b), want) {
			t.Errorf("%s: %d %s, want %s", body, res.StatusCode, b, want)
		}
	}
}

// However the arguments are cut, what is read of them is the start of the real ones.
func TestPartialArgs(t *testing.T) {
	const program = "root = View([a])\na = Note(\"é \\\" 5\u2028\")\n"
	full, _ := json.Marshal(showArgs{ID: "x", Title: "T", Program: program})
	longest := ""
	for i := bytes.Index(full, []byte("root")); i < len(full)-1; i++ {
		a, ok := partialArgs(string(full[:i]))
		if !ok || !strings.HasPrefix(program, strings.TrimSuffix(a.Program, "\ufffd")) {
			t.Fatalf("%q gave %+v, %v", full[:i], a, ok)
		}
		longest = a.Program
	}
	if longest != program {
		t.Errorf("the end is missing: %q", longest)
	}
}

func TestPage(t *testing.T) {
	_, url := start(t, "")
	for path, code := range map[string]int{"/": 200, "/api/sessions": 200, "/api/sessions/halls": 200, "/api/sessions/nope": 404} {
		res, err := http.Get(url + path)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != code {
			t.Errorf("%s: %d, want %d", path, res.StatusCode, code)
		}
	}
}
