package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// replies returns a model that streams the words, then ends the way end says.
func replies(end func(context.Context, *minyan.Message), words ...string) minyan.StreamFn {
	return func(ctx context.Context, _ minyan.Model, _ minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
		m := minyan.Assistant("")
		on(minyan.StreamEvent{Type: minyan.StreamStart, Partial: &m})
		text := ""
		for _, w := range words {
			text += w
			m = minyan.Assistant(text)
			sofar := m
			on(minyan.StreamEvent{Type: minyan.StreamTextDelta, Delta: w, Partial: &sofar})
		}
		end(ctx, &m)
		return m
	}
}

func finishes(context.Context, *minyan.Message) {}

func fails(_ context.Context, m *minyan.Message) {
	m.StopReason, m.ErrorMessage = minyan.StopError, "overloaded"
}

func waits(ctx context.Context, m *minyan.Message) {
	<-ctx.Done()
	m.StopReason = minyan.StopAborted
}

func newAgent(model minyan.StreamFn, history ...minyan.Message) *minyan.Agent {
	return minyan.New(minyan.Options{Model: anthropic.Chat("test"), Messages: history, Loop: minyan.LoopConfig{Stream: model}})
}

// saved returns the conversation on disk, one "role stopReason text" per message.
func saved(t *testing.T, s store) string {
	t.Helper()
	msgs, err := s.load()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	parent := ""
	for _, m := range msgs {
		if m.ParentID != parent {
			t.Errorf("message %s follows %q, want %q", m.ID, m.ParentID, parent)
		}
		parent = m.ID
		out = append(out, strings.Join(strings.Fields(string(m.Role)+" "+string(m.StopReason)+" "+m.Text()), " "))
	}
	return strings.Join(out, " | ")
}

// writer calls fn on every write.
type writer func(string) error

func (w writer) Write(p []byte) (int, error) { return len(p), w(string(p)) }

func TestWhatIsSaved(t *testing.T) {
	gone := errors.New("the reader is gone")
	for _, tt := range []struct {
		name  string
		model minyan.StreamFn
		stop  bool  // the user stops after "Once "
		write error // the output breaks at "Once "
		want  string
		err   error
	}{
		{name: "finished", model: replies(finishes, "Once ", "upon"), want: "user hi | assistant stop Once upon"},
		{name: "stopped", model: replies(waits, "Once "), stop: true, want: "user hi | assistant aborted Once", err: context.Canceled},
		{name: "reader gone", model: replies(waits, "Once "), write: gone, want: "user hi | assistant aborted Once", err: gone},
		{name: "failed", model: replies(fails, "Once "), want: "user hi | assistant error Once", err: errAny},
		{name: "nothing arrived", model: replies(fails), want: "user hi", err: errAny},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := store{path: filepath.Join(t.TempDir(), "chat.json")}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err := ask(ctx, newAgent(tt.model), s, "hi", writer(func(text string) error {
				if tt.stop {
					cancel()
				}
				return tt.write
			}))
			if (err != nil) != (tt.err != nil) || tt.err != errAny && !errors.Is(err, tt.err) {
				t.Errorf("err = %v, want %v", err, tt.err)
			}
			if got := saved(t, s); got != tt.want {
				t.Errorf("saved %q, want %q", got, tt.want)
			}
		})
	}
}

var errAny = errors.New("any error")

// A crash can't be caught, so look at the file at the moment one could happen.
func TestCrashKeepsTheDraft(t *testing.T) {
	s := store{path: filepath.Join(t.TempDir(), "chat.json")}
	crashed := ""
	err := ask(context.Background(), newAgent(replies(finishes, "Once ", "upon ", "a time")), s, "hi", writer(func(text string) error {
		if text == "a time" {
			crashed = saved(t, s)
		}
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if want := "user hi | assistant aborted Once upon"; crashed != want {
		t.Fatalf("on disk mid-reply: %q, want %q", crashed, want)
	}
	if got, want := saved(t, s), "user hi | assistant stop Once upon a time"; got != want {
		t.Fatalf("on disk at the end: %q, want %q", got, want)
	}
}

func TestGoingOnFromAPartialReply(t *testing.T) {
	s := store{path: filepath.Join(t.TempDir(), "chat.json")}
	if err := ask(context.Background(), newAgent(replies(fails, "Once ")), s, "hi", io.Discard); err == nil {
		t.Fatal("want an error")
	}
	history, err := s.load()
	if err != nil {
		t.Fatal(err)
	}
	seen := ""
	model := func(_ context.Context, _ minyan.Model, req minyan.StreamRequest, _ func(minyan.StreamEvent)) minyan.Message {
		for _, m := range req.Messages {
			seen += string(m.Role) + ":" + m.Content[0].Text + "|"
		}
		return minyan.Assistant("upon a time")
	}
	if err := ask(context.Background(), newAgent(model, history...), s, "go on", io.Discard); err != nil {
		t.Fatal(err)
	}
	if want := "user:hi|assistant:Once |user:go on|"; seen != want {
		t.Fatalf("the model saw %q, want %q", seen, want)
	}
}
