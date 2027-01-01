package subagents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/anthropic"
)

var model = anthropic.Chat("test")

type ctxKey struct{}

// lastText is the text of the newest message in a request.
func lastText(req minyan.StreamRequest) string {
	var b strings.Builder
	for _, p := range req.Messages[len(req.Messages)-1].Content {
		b.WriteString(p.Text + p.ToolOutput)
	}
	return b.String()
}

func calls(calls ...string) minyan.Message {
	m := minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopToolUse}
	for i, c := range calls {
		name, args, _ := strings.Cut(c, " ")
		m.Content = append(m.Content, provider.Part{Type: provider.PartToolCall, ToolCallID: fmt.Sprint(name, i), ToolName: name, ToolInput: json.RawMessage(args)})
	}
	return m
}

// worker is a sub-agent that takes a second per reply. It answers "re: <message>", and does what
// some messages say.
func worker(ctx context.Context, _ minyan.Model, req minyan.StreamRequest, _ func(minyan.StreamEvent)) minyan.Message {
	text := lastText(req)
	switch text {
	case "panic":
		panic("boom")
	case "fail":
		return minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopError, ErrorMessage: "overloaded"}
	case "look":
		return calls(`look {"at":"it"}`)
	case "who":
		user, _ := ctx.Value(ctxKey{}).(string)
		return minyan.Assistant("user " + user)
	}
	select {
	case <-time.After(time.Second):
		return minyan.Assistant("re: " + text)
	case <-ctx.Done():
		m := minyan.Assistant("part of " + text)
		m.StopReason = minyan.StopAborted
		return m
	}
}

type lookArgs struct {
	At string `json:"at"`
}

func newWorker(string) *minyan.Agent {
	look := minyan.NewTool("look", "", func(ctx context.Context, _ lookArgs) (string, error) {
		time.Sleep(10 * time.Second)
		return "seen", nil
	})
	return minyan.New(minyan.Options{Model: model, Tools: []minyan.Tool{look}, Loop: minyan.LoopConfig{Stream: worker}})
}

func newSubs(change func(*Options)) *Subagents {
	o := Options{Agents: []Agent{{Name: "worker", Description: "Works.", New: newWorker}}}
	if change != nil {
		change(&o)
	}
	return New(o)
}

// call runs one of the tools, as the loop would.
func call(t *testing.T, s *Subagents, name, args string) (string, error) {
	t.Helper()
	return callCtx(t.Context(), t, s, name, args)
}

func callCtx(ctx context.Context, t *testing.T, s *Subagents, name, args string) (string, error) {
	t.Helper()
	for _, tool := range s.Plugin().Tools {
		if tool.Name == name {
			if err := minyan.ValidateArgs(tool.Parameters, json.RawMessage(args)); err != nil {
				return "", err
			}
			res, err := tool.Execute(ctx, "1", json.RawMessage(args), nil)
			return minyan.Message{Content: res.Content}.Text(), err
		}
	}
	t.Fatalf("no tool %s", name)
	return "", nil
}

func start(t *testing.T, s *Subagents, message string) (id string) {
	t.Helper()
	text, err := call(t, s, "send_to_subagent", `{"agent":"worker","message":"`+message+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	_, id, _ = strings.Cut(text, "conversation_id: ")
	return id
}

func followUp(t *testing.T, s *Subagents, id, message string) {
	t.Helper()
	if _, err := call(t, s, "send_to_subagent", `{"conversation_id":"`+id+`","message":"`+message+`"}`); err != nil {
		t.Fatal(err)
	}
}

// check returns what check_subagent says, with the ID replaced by ID.
func check(t *testing.T, s *Subagents, id string, wait int) string {
	t.Helper()
	text, err := call(t, s, "check_subagent", fmt.Sprintf(`{"conversation_id":%q,"wait_seconds":%d}`, id, wait))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(text, id, "ID")
}

func expect(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestConversation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSubs(nil)
		defer s.Close()
		began := time.Now()
		id := start(t, s, "A")
		expect(t, check(t, s, id, 0), "ID (worker): running, 0s, 0 tool calls")
		if time.Since(began) != 0 {
			t.Error("sending or checking waited for the sub-agent")
		}
		expect(t, check(t, s, id, 60), "ID (worker): done, 1s, 0 tool calls\n\nAnswer:\nre: A")
		if time.Since(began) != time.Second {
			t.Error("the wait did not end with the work")
		}
		expect(t, check(t, s, id, 60), "ID (worker): done, 1s, 0 tool calls\n\nAnswer:\nre: A") // asked again

		followUp(t, s, id, "B")
		expect(t, check(t, s, id, 60), "ID (worker): done, 1s, 0 tool calls\n\nAnswer:\nre: B")
		var got []string
		for _, m := range s.convs[0].agent.Messages() {
			got = append(got, m.Text())
		}
		expect(t, strings.Join(got, ", "), "A, re: A, B, re: B")
	})
}

func TestFollowUpWhileRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSubs(nil)
		defer s.Close()
		id := start(t, s, "A")
		synctest.Wait() // else B can still join the first request, and share its answer
		followUp(t, s, id, "B")
		followUp(t, s, id, "C")
		// No answer is lost, though Prompt returns only the last one.
		expect(t, check(t, s, id, 60), "ID (worker): done, 3s, 0 tool calls\n\nAnswer:\nre: A\n\n---\n\nre: B\n\n---\n\nre: C")
	})
}

func TestProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSubs(nil)
		defer s.Close()
		id := start(t, s, "look")
		expect(t, check(t, s, id, 5), "ID (worker): running, 5s, 1 tool calls\nLatest tool calls:\n- look {\"at\":\"it\"}")
		expect(t, check(t, s, id, 60), "ID (worker): done, 11s, 1 tool calls\n\nAnswer:\nre: seen")
	})
}

func TestStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ended := make(chan Status, 10)
		s := newSubs(func(o *Options) { o.OnDone = func(c Conversation) { ended <- c.Status } })
		defer s.Close()
		stop := func(id, want string) {
			t.Helper()
			text, err := call(t, s, "stop_subagent", `{"conversation_id":"`+id+`"}`)
			if err != nil {
				t.Fatal(err)
			}
			expect(t, strings.ReplaceAll(text, id, "ID"), want)
		}
		id := start(t, s, "A")
		synctest.Wait()
		followUp(t, s, id, "dropped")
		synctest.Wait()
		stop(id, "ID is stopped.")
		synctest.Wait()
		expect(t, check(t, s, id, 0), "ID (worker): stopped, 0s, 0 tool calls\n\nAnswer:\npart of A")
		stop(id, "ID was not running.")
		if n := s.Notices(); n != nil {
			t.Errorf("a notice about something the model did itself: %v", n)
		}
		followUp(t, s, id, "B")
		expect(t, check(t, s, id, 60), "ID (worker): done, 1s, 0 tool calls\n\nAnswer:\nre: B")

		// A follow-up right after a stop, while the aborted tool still runs.
		followUp(t, s, id, "look")
		time.Sleep(time.Second)
		stop(id, "ID is stopped.")
		expect(t, check(t, s, id, 0), "ID (worker): stopping, 1s, 1 tool calls\nLatest tool calls:\n- look {\"at\":\"it\"}")
		followUp(t, s, id, "C")
		if got := check(t, s, id, 60); !strings.Contains(got, "done, 11s") || !strings.HasSuffix(got, "re: C") {
			t.Errorf("got %s", got)
		}
		synctest.Wait()
		close(ended)
		var got []Status
		for st := range ended {
			got = append(got, st)
		}
		if !slices.Equal(got, []Status{Stopped, Done, Done}) {
			t.Errorf("OnDone: %v", got)
		}
	})
}

func TestFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSubs(func(o *Options) {
			o.MaxRunning = 1
			o.Agents = append(o.Agents,
				Agent{Name: "broken", New: func(string) *minyan.Agent { return minyan.New(minyan.Options{}) }},
				Agent{Name: "none", New: func(string) *minyan.Agent { return nil }})
		})
		defer s.Close()
		id := start(t, s, "fail")
		expect(t, check(t, s, id, 60), "ID (worker): failed, 0s, 0 tool calls, error: overloaded")
		followUp(t, s, id, "panic")
		expect(t, check(t, s, id, 60), "ID (worker): failed, 0s, 0 tool calls, error: the sub-agent panicked: boom")
		followUp(t, s, id, "A")

		for args, want := range map[string]string{
			`{"message":"x"}`:                                                 "agent must be one of: worker, broken, none",
			`{"message":"x","agent":"other"}`:                                 "must be one of",
			`{"message":" ","agent":"worker"}`:                                "message is empty",
			`{"message":"x","agent":"worker"}`:                                "1 sub-agents are running, which is the limit",
			`{"message":"x","agent":"none"}`:                                  "could not be created",
			`{"message":"x","conversation_id":"nope"}`:                        `no conversation "nope"`,
			`{"message":"x","agent":"broken","conversation_id":"` + id + `"}`: `is with "worker", not "broken"`,
		} {
			if _, err := call(t, s, "send_to_subagent", args); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: got %v", args, err)
			}
		}
		expect(t, check(t, s, id, 60), "ID (worker): done, 1s, 0 tool calls\n\nAnswer:\nre: A")

		// An agent that can't run at all must not be retried forever because a message is queued.
		c := &conversation{Conversation: Conversation{ID: "b", Agent: "broken"}, agent: minyan.New(minyan.Options{})}
		c.agent.Steer("queued")
		s.mu.Lock()
		s.convs = append(s.convs, c)
		if err := s.start(t.Context(), c, "x"); err != nil {
			t.Error(err)
		}
		s.mu.Unlock()
		if got := check(t, s, "b", 60); !strings.Contains(got, "failed") || !strings.Contains(got, "no model configured") {
			t.Errorf("got %s", got)
		}
	})
}

// The work goes on after the ctx of the tool call ended, and keeps its values.
func TestOutlivesTheCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSubs(nil)
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), ctxKey{}, "dana"))
		if _, err := callCtx(ctx, t, s, "send_to_subagent", `{"message":"who"}`); err != nil { // the only agent is the default
			t.Fatal(err)
		}
		cancel()
		id := s.Conversations()[0].ID
		expect(t, check(t, s, id, 60), "ID (worker): done, 0s, 0 tool calls\n\nAnswer:\nuser dana")

		// Close ends the work and allows no more.
		followUp(t, s, id, "A")
		s.Close()
		if c := s.Conversations()[0]; c.Status != Stopped {
			t.Errorf("after Close: %+v", c)
		}
		if _, err := call(t, s, "send_to_subagent", `{"message":"x"}`); !errors.Is(err, errClosed) {
			t.Errorf("got %v", err)
		}
	})
}

func TestCheckAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSubs(nil)
		defer s.Close()
		all := func() string {
			t.Helper()
			text, err := call(t, s, "check_subagent", `{"wait_seconds":60}`)
			if err != nil {
				t.Fatal(err)
			}
			return regexp.MustCompile(`worker-\w+`).ReplaceAllString(text, "ID")
		}
		expect(t, all(), "No conversations yet.")
		start(t, s, "look")
		id := start(t, s, "A")
		expect(t, all(), "- ID (worker): running, 1s, 1 tool calls\n- ID (worker): done, 1s, 0 tool calls, has an answer you haven't read")
		check(t, s, id, 0)
		expect(t, all(), "- ID (worker): done, 11s, 1 tool calls, has an answer you haven't read\n- ID (worker): done, 1s, 0 tool calls")
	})
}

var ids = regexp.MustCompile(`worker-[a-z0-9]{8}`)

// mainModel starts two sub-agents, says "started", and reads the answers it is told about. It
// records the tools of each request.
func mainModel(tools *[]string) minyan.StreamFn {
	return func(ctx context.Context, _ minyan.Model, req minyan.StreamRequest, _ func(minyan.StreamEvent)) minyan.Message {
		var names []string
		for _, d := range req.Tools {
			names = append(names, d.Name+string(d.Parameters)+d.Description)
		}
		*tools = append(*tools, strings.Join(names, " "))
		if ctx.Err() != nil {
			return minyan.Message{Role: minyan.RoleAssistant, StopReason: minyan.StopAborted}
		}
		text := lastText(req)
		switch {
		case text == "go":
			return calls(`send_to_subagent {"message":"A"}`, `send_to_subagent {"message":"look"}`)
		case strings.Contains(text, "Automatic notice"):
			var out []string
			for _, id := range ids.FindAllString(text, -1) {
				out = append(out, `check_subagent {"conversation_id":"`+id+`"}`)
			}
			return calls(out...)
		case strings.Contains(text, "Answer:"):
			_, answer, _ := strings.Cut(text, "Answer:\n")
			return minyan.Assistant("got " + answer)
		}
		return minyan.Assistant("started")
	}
}

func transcript(a *minyan.Agent) string {
	var out []string
	for _, m := range a.Messages() {
		if m.Role == minyan.RoleAssistant && m.Text() != "" {
			out = append(out, m.Text())
		}
	}
	return strings.Join(out, ", ")
}

func TestMainAgentIsTold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tools []string
		s := newSubs(nil)
		defer s.Close()
		a := minyan.New(minyan.Options{Model: model, Plugins: []minyan.Plugin{s.Plugin()}, Loop: minyan.LoopConfig{Stream: mainModel(&tools)}})
		began := time.Now()
		reply, err := a.Prompt(t.Context(), "go")
		if err != nil || reply.Text() != "started" || time.Since(began) != 0 {
			t.Fatalf("got %q, %v after %s", reply.Text(), err, time.Since(began))
		}
		time.Sleep(5 * time.Second)
		if _, err := a.Prompt(t.Context(), "hi"); err != nil { // the notice comes with the prompt
			t.Fatal(err)
		}
		time.Sleep(30 * time.Second)
		if _, err := a.Send(t.Context(), s.Notices()...); err != nil { // an app that reacts to OnDone
			t.Fatal(err)
		}
		expect(t, transcript(a), "started, got re: A, got re: seen")
		if n := s.Notices(); n != nil {
			t.Errorf("told twice: %v", n)
		}
		for _, names := range tools {
			if names != tools[0] {
				t.Fatal("the tools changed, which loses the prompt cache")
			}
		}
	})
}

func TestWaitForAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tools []string
		s := newSubs(func(o *Options) { o.WaitForAll = true })
		defer s.Close()
		a := minyan.New(minyan.Options{Model: model, Plugins: []minyan.Plugin{s.Plugin()}, Loop: minyan.LoopConfig{Stream: mainModel(&tools)}})
		if _, err := a.Prompt(t.Context(), "go"); err != nil {
			t.Fatal(err)
		}
		expect(t, transcript(a), "started, got re: A, got re: seen")

		// A run that is aborted while it waits says so.
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		if _, err := a.Prompt(ctx, "go"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v", err)
		}
	})
}

// Many follow-ups while runs end: every one must get an answer.
func TestNoFollowUpIsLost(t *testing.T) {
	s := New(Options{Agents: []Agent{{Name: "echo", New: func(string) *minyan.Agent {
		return minyan.New(minyan.Options{Model: model, Loop: minyan.LoopConfig{
			Stream: func(_ context.Context, _ minyan.Model, req minyan.StreamRequest, _ func(minyan.StreamEvent)) minyan.Message {
				var texts []string // since the last answer: one that comes as a run starts shares its request
				for _, m := range req.Messages {
					if m.Role == provider.RoleAssistant {
						texts = nil
						continue
					}
					for _, p := range m.Content {
						texts = append(texts, "re: "+p.Text)
					}
				}
				return minyan.Assistant(strings.Join(texts, " "))
			}}})
	}}}})
	defer s.Close()
	c, _, err := s.send(t.Context(), "", "", "first")
	if err != nil {
		t.Fatal(err)
	}
	const n = 200
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			if _, _, err := s.send(t.Context(), "", c.ID, fmt.Sprint(i, ".")); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	text := check(t, s, c.ID, 30)
	for i := range n {
		if !strings.Contains(text, fmt.Sprint("re: ", i, ".")) {
			t.Fatalf("no answer to %d", i)
		}
	}
}

func TestNewPanics(t *testing.T) {
	for name, agents := range map[string][]Agent{
		"none":    nil,
		"unnamed": {{New: newWorker}},
		"no New":  {{Name: "a"}},
		"twice":   {{Name: "a", New: newWorker}, {Name: "a", New: newWorker}},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			New(Options{Agents: agents})
		}()
	}
}

// Nobody can approve a sub-agent's tool call, so it is denied and the work goes on.
func TestApprovalsAreDenied(t *testing.T) {
	s := newSubs(func(o *Options) {
		o.Agents[0].New = func(string) *minyan.Agent {
			look := minyan.NewTool("look", "", func(context.Context, lookArgs) (string, error) {
				t.Error("the tool ran")
				return "", nil
			}).RequireApproval()
			return minyan.Define(model).Tools(look).With(func(o *minyan.Options) { o.Loop.Stream = worker }).New()
		}
	})
	defer s.Close()
	id := start(t, s, "look")
	if got := check(t, s, id, 10); !strings.Contains(got, "can't ask for approval") {
		t.Errorf("check = %s", got)
	}
	if c := s.Conversations()[0]; c.Status != Done {
		t.Errorf("conversation = %+v", c)
	}
}
