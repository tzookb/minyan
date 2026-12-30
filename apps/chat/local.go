package chat

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider"
)

// Local is a minyan.LoopConfig.Stream for models on the user's own machine, behind Ollama, LM Studio,
// llama.cpp and the like. Those servers and the small models they run differ from the big vendors:
//
//   - A model may not take tools at all. It is then asked again without them, and attached text files
//     and images go into the message instead.
//   - A model may write a tool call as text. When that is all it wrote, it is run as the call it is.
//   - Reasoning may come as <think> tags in the text.
//   - The server may be off, or answer with nothing. The user is told so in words that help.
//
// Set LocalTransport on the model's HTTP client too, for servers that can't stream.
type Local struct {
	Folder  string // Chat.Folder
	NoTools bool   // known not to take tools
	// OnNoTools, if set, is called when the model turns out not to take tools, to remember it.
	OnNoTools func()
	Next      minyan.StreamFn // nil is minyan.GoaiStream
}

func (l Local) Stream(ctx context.Context, model minyan.Model, req minyan.StreamRequest, on func(minyan.StreamEvent)) minyan.Message {
	next := l.Next
	if next == nil {
		next = minyan.GoaiStream
	}
	started := false
	call := func() minyan.Message {
		think := thinkTags{on: on}
		msg := next(ctx, model, req, func(e minyan.StreamEvent) {
			switch e.Type {
			case minyan.StreamStart:
				if started { // the second attempt goes on with the same message
					return
				}
				started = true
			case minyan.StreamDone, minyan.StreamError:
				return // not final yet
			case minyan.StreamTextDelta:
				think.text(e)
				return
			}
			on(e)
		})
		think.flush()
		return msg
	}

	if l.NoTools {
		req = withoutTools(req, l.Folder)
	}
	msg := call()
	if len(req.Tools) > 0 && msg.StopReason == minyan.StopError && len(msg.Content) == 0 && noToolSupport.MatchString(msg.ErrorMessage) {
		if l.OnNoTools != nil {
			l.OnNoTools()
		}
		req = withoutTools(req, l.Folder)
		msg = call()
	}
	msg.Content = splitThinking(msg.Content)
	end := minyan.StreamDone
	switch msg.StopReason {
	case minyan.StopError:
		end = minyan.StreamError
		msg.ErrorMessage = explain(msg)
	case minyan.StopStop:
		if tc, ok := writtenCall(msg, req.Tools); ok {
			msg.Content = append(slices.DeleteFunc(msg.Content, func(p minyan.Part) bool { return p.Type == provider.PartText }), tc)
			msg.StopReason = minyan.StopToolUse
		} else if !slices.ContainsFunc(msg.Content, func(p minyan.Part) bool { return p.Type != provider.PartReasoning }) {
			end = minyan.StreamError
			msg.StopReason, msg.Err = minyan.StopError, errEmptyReply
			msg.ErrorMessage = errEmptyReply.Error()
		}
	}
	on(minyan.StreamEvent{Type: end, Partial: &msg})
	return msg
}

var errEmptyReply = errors.New("the model sent an empty reply; try again, or try a larger model")

// Ollama: "... does not support tools". llama.cpp: "tools param requires --jinja flag". vLLM: "\"auto\"
// tool choice requires --enable-auto-tool-choice". LM Studio and others: variations of these.
var noToolSupport = regexp.MustCompile(`(?i)(tool|function)[^.]{0,60}(not support|unsupported|requires? --)|(not support|unsupported)[^.]{0,60}(tool|function)`)

func explain(msg minyan.Message) string {
	var refused *net.OpError
	if errors.As(msg.Err, &refused) && refused.Op == "dial" {
		where := "the server"
		var u *url.Error
		if errors.As(msg.Err, &u) {
			if at, err := url.Parse(u.URL); err == nil {
				where = at.Scheme + "://" + at.Host
			}
		}
		return "nothing answers at " + where + ". Start the program that runs the model, then send the message again"
	}
	return msg.ErrorMessage
}

// withoutTools takes the tools out of a request. What earlier tool calls returned becomes text, and so
// do attached files, which the model can't open.
func withoutTools(req minyan.StreamRequest, folder string) minyan.StreamRequest {
	req.Tools, req.ToolSearch = nil, nil
	var out []provider.Message
	for _, m := range req.Messages {
		role := m.Role
		if role == provider.RoleTool {
			role = provider.RoleUser
		}
		var content []provider.Part
		for _, p := range m.Content {
			switch {
			case p.Type == provider.PartToolCall:
				continue
			case p.Type == provider.PartToolResult:
				p = minyan.Text(fmt.Sprintf("[Result of the tool %s]\n%s", p.ToolName, p.ToolOutput))
			case p.Type == provider.PartText && p.Filename != "":
				p = inline(folder, p.Filename)
			}
			content = append(content, p)
		}
		if len(content) == 0 {
			continue
		}
		// The chat templates of many models want user and assistant to take turns.
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Content = append(out[n-1].Content, content...)
			continue
		}
		out = append(out, provider.Message{Role: role, Content: content, ProviderOptions: m.ProviderOptions})
	}
	req.Messages = out
	return req
}

const maxInline = 50 << 10 // of one text file; small models have small windows

func inline(folder, name string) provider.Part {
	data, err := readStored(folder, filepath.Base(name))
	switch {
	case err != nil:
		return minyan.Text("[" + err.Error() + "]")
	case imageType(data) != "" && len(data) <= maxImage:
		return minyan.Image(imageType(data), data)
	case isText(data):
		text, cut := string(data), ""
		if len(text) > maxInline {
			text, cut = strings.ToValidUTF8(text[:maxInline], ""), "\n[the rest was left out]"
		}
		return minyan.Text(fmt.Sprintf("[Attached file %q]\n%s%s\n[End of the file]", givenName(name), text, cut))
	}
	return minyan.Text(fmt.Sprintf("[Attached file %q can't be opened by this model]", givenName(name)))
}

var callWrapper = regexp.MustCompile("(?s)^(?:<tool_call>|\\[TOOL_CALLS\\]|```(?:json|tool_call)?)?\\s*(.*?)\\s*(?:</tool_call>|```)?$")

// writtenCall finds a tool call that the model wrote as text. Only a reply that is nothing else counts,
// and only for a tool it has: an example of a call in an answer must not run.
func writtenCall(msg minyan.Message, tools []minyan.Tool) (minyan.Part, bool) {
	if len(msg.ToolCalls()) > 0 {
		return minyan.Part{}, false
	}
	m := callWrapper.FindStringSubmatch(strings.TrimSpace(msg.Text()))
	if m == nil {
		return minyan.Part{}, false
	}
	body := []byte(m[1])
	var list []json.RawMessage
	if json.Unmarshal(body, &list) == nil && len(list) == 1 {
		body = list[0]
	}
	var call struct {
		Name       string
		Arguments  json.RawMessage
		Parameters json.RawMessage
	}
	if json.Unmarshal(body, &call) != nil {
		return minyan.Part{}, false
	}
	args := call.Arguments
	if args == nil {
		args = call.Parameters
	}
	var quoted string
	if json.Unmarshal(args, &quoted) == nil {
		args = json.RawMessage(quoted)
	}
	var object map[string]any
	if json.Unmarshal(args, &object) != nil || object == nil ||
		!slices.ContainsFunc(tools, func(t minyan.Tool) bool { return t.Name == call.Name }) {
		return minyan.Part{}, false
	}
	return minyan.Part{Type: provider.PartToolCall, ToolCallID: fmt.Sprintf("written_%d", msg.Timestamp), ToolName: call.Name, ToolInput: args}, true
}

const thinkOpen, thinkClose = "<think>", "</think>"

// thinkTags turns the text between <think> tags at the start of a reply into thinking events.
type thinkTags struct {
	on     func(minyan.StreamEvent)
	state  int // 0: before the reply, 1: thinking, 2: replying
	held   string
	latest minyan.StreamEvent
}

func (t *thinkTags) text(e minyan.StreamEvent) {
	t.latest = e
	t.held += e.Delta
	if t.state == 0 {
		start := strings.TrimLeft(t.held, " \r\n\t")
		switch {
		case strings.HasPrefix(start, thinkOpen):
			t.state, t.held = 1, start[len(thinkOpen):]
		case strings.HasPrefix(thinkOpen, start):
			return // too early to tell
		default:
			t.state = 2
		}
	}
	if t.state == 1 {
		if thought, rest, ok := strings.Cut(t.held, thinkClose); ok {
			t.send(minyan.StreamThinkingDelta, thought)
			t.state, t.held = 2, strings.TrimLeft(rest, " \r\n\t")
		} else {
			keep := 0 // the end may be the start of the closing tag
			for n := min(len(t.held), len(thinkClose)-1); n > 0 && keep == 0; n-- {
				if strings.HasPrefix(thinkClose, t.held[len(t.held)-n:]) {
					keep = n
				}
			}
			t.send(minyan.StreamThinkingDelta, t.held[:len(t.held)-keep])
			t.held = t.held[len(t.held)-keep:]
			return
		}
	}
	t.send(minyan.StreamTextDelta, t.held)
	t.held = ""
}

func (t *thinkTags) flush() {
	kind := minyan.StreamTextDelta
	if t.state == 1 {
		kind = minyan.StreamThinkingDelta
	}
	t.send(kind, t.held)
	t.held = ""
}

func (t *thinkTags) send(kind, text string) {
	if text != "" {
		e := t.latest
		e.Type, e.Delta = kind, text
		t.on(e)
	}
}

// splitThinking does the same to the finished reply. Some chat templates write the opening tag
// themselves, so that only the closing one arrives.
func splitThinking(content minyan.Parts) minyan.Parts {
	i := slices.IndexFunc(content, func(p minyan.Part) bool { return p.Type == provider.PartText })
	if i < 0 {
		return content
	}
	text := strings.TrimLeft(content[i].Text, " \r\n\t")
	opened := strings.HasPrefix(text, thinkOpen)
	thought, rest, closed := strings.Cut(strings.TrimPrefix(text, thinkOpen), thinkClose)
	if !opened && !closed {
		return content
	}
	var parts minyan.Parts
	if strings.TrimSpace(thought) != "" {
		parts = append(parts, minyan.Part{Type: provider.PartReasoning, Text: strings.TrimSpace(thought)})
	}
	if rest = strings.TrimLeft(rest, " \r\n\t"); rest != "" {
		p := content[i]
		p.Text = rest
		parts = append(parts, p)
	}
	return slices.Concat(content[:i], parts, content[i+1:])
}

// LocalTransport helps servers of the OpenAI API that answer a streaming request in one piece: it turns
// that answer into a stream. Nil next is http.DefaultTransport.
func LocalTransport(next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return wholeReplies{next}
}

type wholeReplies struct{ next http.RoundTripper }

func (t wholeReplies) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := t.next.RoundTrip(r)
	if err != nil || res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") ||
		!strings.HasSuffix(r.URL.Path, "/chat/completions") {
		return res, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if stream := asStream(body); stream != nil {
		body = stream
		res.Header.Set("Content-Type", "text/event-stream")
	}
	res.Header.Del("Content-Length")
	res.ContentLength = int64(len(body))
	res.Body = io.NopCloser(bytes.NewReader(body))
	return res, nil
}

// asStream turns a finished chat completion into a stream of one chunk, or returns nil when body is
// something else.
func asStream(body []byte) []byte {
	var reply map[string]any
	if json.Unmarshal(body, &reply) != nil {
		return nil
	}
	choices, _ := reply["choices"].([]any)
	if len(choices) == 0 {
		return nil
	}
	first, _ := choices[0].(map[string]any)
	message, ok := first["message"].(map[string]any)
	if !ok {
		return nil
	}
	calls, _ := message["tool_calls"].([]any)
	for i, c := range calls {
		if call, ok := c.(map[string]any); ok {
			call["index"] = i
		}
	}
	delete(first, "message")
	first["delta"] = message
	first["finish_reason"] = cmp.Or[any](first["finish_reason"], "stop")
	reply["choices"] = []any{first}
	b, err := json.Marshal(reply)
	if err != nil {
		return nil
	}
	return fmt.Appendf(nil, "data: %s\n\ndata: [DONE]\n\n", b)
}
