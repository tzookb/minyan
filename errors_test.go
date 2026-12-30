package minyan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zendev-sh/goai/provider/anthropic"
	"github.com/zendev-sh/goai/provider/compat"
	"github.com/zendev-sh/goai/provider/google"
)

// How a reply ended has to survive the way through goai, for each of the wire formats: a reply that
// was cut off or blocked must not look like a finished one.
func TestHowRepliesEnd(t *testing.T) {
	vendors := []struct {
		name  string
		model func(url string) Model
		text  string            // the events of a reply that says "Hel"
		end   string            // the event that ends it, with %s for the reason
		says  map[string]string // the vendor's words for the reasons below
	}{
		{
			name:  "openai-compatible",
			model: func(url string) Model { return compat.Chat("m", compat.WithBaseURL(url)) },
			text:  `data: {"id":"1","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"Hel"}}]}` + "\n\n",
			end:   `data: {"id":"1","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"%s"}]}` + "\n\ndata: [DONE]\n\n",
			says:  map[string]string{"done": "stop", "length": "length", "blocked": "content_filter"},
		},
		{
			name: "google",
			model: func(url string) Model {
				return google.Chat("gemini-3-pro", google.WithAPIKey("k"), google.WithBaseURL(url))
			},
			text: `data: {"candidates":[{"content":{"parts":[{"text":"Hel"}]}}]}` + "\n\n",
			end:  `data: {"candidates":[{"content":{"parts":[]},"finishReason":"%s"}]}` + "\n\n",
			says: map[string]string{"done": "STOP", "length": "MAX_TOKENS", "blocked": "SAFETY", "failed": "MALFORMED_FUNCTION_CALL"},
		},
		{
			name: "anthropic",
			model: func(url string) Model {
				return anthropic.Chat("claude-opus-5-6", anthropic.WithAPIKey("k"), anthropic.WithBaseURL(url))
			},
			text: `data: {"type":"message_start","message":{"id":"1","model":"m","usage":{"input_tokens":1}}}` + "\n\n" +
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hel"}}` + "\n\n",
			end: `data: {"type":"message_delta","delta":{"stop_reason":"%s"},"usage":{"output_tokens":1}}` + "\n\n" +
				`data: {"type":"message_stop"}` + "\n\n",
			says: map[string]string{"done": "end_turn", "length": "max_tokens", "blocked": "refusal"},
		},
	}
	for _, v := range vendors {
		for _, want := range []struct {
			ending string
			stop   StopReason
			err    error
		}{
			{"done", StopStop, nil},
			{"length", StopLength, nil},
			{"blocked", StopError, ErrContentFilter},
			{"failed", StopError, errVendorFailed},
			{"cut off", StopError, ErrIncompleteReply},
		} {
			body := v.text
			if want.ending != "cut off" {
				word, ok := v.says[want.ending]
				if !ok {
					continue // the vendor has no such reason
				}
				body += fmt.Sprintf(v.end, word)
			}
			t.Run(v.name+"/"+want.ending, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, body)
				}))
				defer srv.Close()
				reply, err := New(Options{Model: v.model(srv.URL)}).Prompt(context.Background(), "hi")
				if reply.StopReason != want.stop || reply.Text() != "Hel" {
					t.Errorf("reply %q, stop reason %q, want %q", reply.Text(), reply.StopReason, want.stop)
				}
				var run *RunError
				if !errors.Is(err, want.err) || errors.As(err, &run) != (want.err != nil) {
					t.Errorf("error %v, want %v", err, want.err)
				}
				if run != nil && (run.Reason != StopError || run.Message == "") {
					t.Errorf("run error %+v", run)
				}
			})
		}
	}
}

func TestGoaiStreamWithoutModel(t *testing.T) {
	msg := GoaiStream(context.Background(), nil, StreamRequest{}, func(StreamEvent) {})
	if msg.StopReason != StopError || msg.Err == nil {
		t.Fatalf("got %+v", msg)
	}
}

func TestNothingToContinue(t *testing.T) {
	s := &scripted{replies: []Message{{Content: Parts{textPart("done")}, StopReason: StopStop}}}
	a := New(Options{Model: fakeModel{}, Loop: LoopConfig{Stream: s.fn}})
	if _, err := a.Continue(context.Background()); !errors.Is(err, ErrNothingToContinue) {
		t.Errorf("empty transcript: %v", err)
	}
	if _, err := a.Prompt(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Continue(context.Background()); !errors.Is(err, ErrNothingToContinue) {
		t.Errorf("after a reply: %v", err)
	}
}

func TestDuplicateToolNames(t *testing.T) {
	s := &scripted{}
	a := New(Options{Model: fakeModel{}, Tools: []Tool{echoTool, echoTool}, Loop: LoopConfig{Stream: s.fn}})
	if _, err := a.Prompt(context.Background(), "go"); err == nil || !strings.Contains(err.Error(), `"echo"`) {
		t.Errorf("error %v", err)
	}
	if len(a.Messages()) != 0 || len(s.requests) != 0 {
		t.Error("the run started")
	}
}

// What the rest of the run adds has no place in the new transcript: a tool result without its call
// makes the vendor reject every later request.
func TestResetDuringRun(t *testing.T) {
	s := &scripted{replies: []Message{callsEcho(StopToolUse), {}, {Content: Parts{textPart("new")}, StopReason: StopStop}}}
	a := New(Options{Model: fakeModel{}, Tools: []Tool{echoTool}, Loop: LoopConfig{Stream: s.fn}})
	unsubscribe := a.Subscribe(func(e Event) {
		if e.Type == EventToolStart {
			a.Reset()
		}
	})
	if _, err := a.Prompt(context.Background(), "go"); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v", err)
	}
	unsubscribe()
	if len(a.Messages()) != 0 || a.LastError() != "" {
		t.Errorf("transcript %+v, last error %q", a.Messages(), a.LastError())
	}
	if _, err := a.Prompt(context.Background(), "again"); err != nil || len(a.Messages()) != 2 {
		t.Errorf("error %v, transcript %+v", err, a.Messages())
	}
}

// Mistakes in a tool are for the model to read, not the end of the app.
func TestBrokenTools(t *testing.T) {
	for _, tt := range []struct {
		name string
		tool Tool
		want string
	}{
		{"no Execute", Tool{Name: "echo"}, "no Execute function"},
		{"PrepareArguments panics", Tool{Name: "echo", Execute: echoTool.Execute,
			PrepareArguments: func(json.RawMessage) json.RawMessage { panic("oops") }}, "panicked: oops"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &scripted{replies: []Message{callsEcho(StopToolUse), {Content: Parts{textPart("done")}, StopReason: StopStop}}}
			a := New(Options{Model: fakeModel{}, Tools: []Tool{tt.tool}, Loop: LoopConfig{Stream: s.fn}})
			if _, err := a.Prompt(context.Background(), "go"); err != nil {
				t.Fatal(err)
			}
			if m := a.Messages()[2]; !m.IsError || !strings.Contains(m.Text(), tt.want) {
				t.Errorf("result %+v", m)
			}
		})
	}
}

func TestAfterToolCallSetsIsErrorEverywhere(t *testing.T) {
	failed := true
	var ended Event
	m := runEchoWith(t, LoopConfig{AfterToolCall: []AfterToolCallHook{
		func(context.Context, ToolCallContext) *AfterToolCallResult {
			return &AfterToolCallResult{IsError: &failed}
		},
	}}, func(e Event) {
		if e.Type == EventToolEnd {
			ended = e
		}
	})
	if !m.IsError || !ended.IsError || !ended.Result.IsError {
		t.Errorf("message %v, event %v, its result %v", m.IsError, ended.IsError, ended.Result.IsError)
	}
}

// A hook that panics while a tool of the same reply runs must not leave that tool behind.
func TestHookPanicStopsRunningTools(t *testing.T) {
	running, stopped := make(chan struct{}), make(chan struct{})
	slow := Tool{Name: "slow", Execute: func(ctx context.Context, _ string, _ json.RawMessage, _ func(ToolResult)) (ToolResult, error) {
		close(running)
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
		}
		close(stopped)
		return ToolResult{}, ctx.Err()
	}}
	s := &scripted{replies: []Message{{Content: Parts{toolCall("1", "slow", `{}`), toolCall("2", "echo", `{"text":"a"}`)}, StopReason: StopToolUse}}}
	a := New(Options{Model: fakeModel{}, Tools: []Tool{slow, echoTool}, Loop: LoopConfig{Stream: s.fn,
		BeforeToolCall: []BeforeToolCallHook{func(_ context.Context, c ToolCallContext) *BeforeToolCallResult {
			if c.ToolCall.Name == "echo" {
				<-running
				panic("hook")
			}
			return nil
		}}}})
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic did not reach the caller")
			}
		}()
		_, _ = a.Prompt(context.Background(), "go")
	}()
	select {
	case <-stopped:
	default:
		t.Error("the tool is still running")
	}
	if a.IsStreaming() {
		t.Error("the agent is still busy")
	}
}
