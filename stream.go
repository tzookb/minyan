package minyan

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/zendev-sh/goai"
	"github.com/zendev-sh/goai/provider"
)

// StreamEvent is one incremental event of a streaming assistant message.
type StreamEvent struct {
	Type       string   `json:"type"` // one of the Stream* constants
	Delta      string   `json:"delta,omitempty"`
	ToolCallID string   `json:"toolCallId,omitempty"`
	ToolName   string   `json:"toolName,omitempty"`
	Partial    *Message `json:"-"`
}

// The values of StreamEvent.Type.
const (
	StreamStart         = "start"
	StreamTextDelta     = "text_delta"
	StreamThinkingDelta = "thinking_delta"
	StreamToolCallStart = "toolcall_start"
	StreamToolCallDelta = "toolcall_delta" // Delta is a piece of the arguments' JSON
	StreamToolCallEnd   = "toolcall_end"
	StreamDone          = "done"
	StreamError         = "error"
)

// StreamOptions are passed through to the stream function.
type StreamOptions struct {
	MaxOutputTokens int
	Temperature     *float64
	MaxRetries      int
	// ProviderOptions are sent as-is (for example {"thinking": {...}} for Anthropic or
	// {"reasoning_effort": "high"} for OpenAI).
	ProviderOptions map[string]any
	// ThinkingOptions maps a thinking level to provider options merged over ProviderOptions. It is
	// not called for ThinkingOff. Nil uses the options minyan knows for the model's vendor, unless
	// ProviderOptions already set up reasoning.
	ThinkingOptions func(ThinkingLevel) map[string]any
	// PromptCaching caches the system prompt and the conversation, so each request (tool steps
	// and follow-up prompts alike) re-reads the earlier history from the cache. See
	// CacheBreakpoints.
	PromptCaching bool
	// CacheTTL is the cache lifetime for Anthropic: "5m" (default) or "1h".
	CacheTTL string
}

// StreamRequest is one provider request.
type StreamRequest struct {
	SystemPrompt string
	Messages     []provider.Message
	// Tools are the definitions to send. Deferred is only set together with ToolSearch.
	Tools []Tool
	// ToolSearch is the vendor's search tool to send along, or nil. See LoopConfig.NativeToolSearch.
	ToolSearch    *provider.ToolDefinition
	ThinkingLevel ThinkingLevel
	// OutputSchema is the JSON Schema the reply has to follow, or nil for free text. See PromptAs.
	OutputSchema json.RawMessage
	Options      StreamOptions
}

// StreamFn streams one assistant message. Contract: it must not fail out of band.
// Failures are encoded in the returned message with StopReason error or aborted, and
// ErrorMessage and Err set. onEvent is called synchronously for every event.
type StreamFn func(ctx context.Context, model Model, req StreamRequest, onEvent func(StreamEvent)) Message

// GoaiStream is the default StreamFn: a single-step goai.StreamText call with tools sent as
// definitions only, so the agent loop (not goai) owns tool execution.
func GoaiStream(ctx context.Context, model Model, req StreamRequest, onEvent func(StreamEvent)) Message {
	msg := Message{Role: RoleAssistant, Model: model.ModelID(), Timestamp: now()}
	onEvent(StreamEvent{Type: StreamStart, Partial: clonePtr(msg)})

	if err := checkAttachments(model, req.Messages); err != nil {
		return finishWithError(ctx, msg, err, onEvent)
	}
	called := model // model itself still says which vendor it is
	if len(req.OutputSchema) > 0 {
		m, err := withOutput(model, req.OutputSchema, len(req.Tools) > 0)
		if err != nil {
			return finishWithError(ctx, msg, err, onEvent)
		}
		called = m
	}
	messages := req.Messages
	if req.Options.PromptCaching {
		messages = CacheBreakpoints(messages, req.Options.CacheTTL)
	}
	opts := []goai.Option{
		goai.WithMessages(messages...),
		goai.WithMaxSteps(1),
	}
	if req.SystemPrompt != "" {
		opts = append(opts, goai.WithSystem(req.SystemPrompt))
	}
	if len(req.Tools) > 0 {
		defs := make([]goai.Tool, 0, len(req.Tools)+1)
		if s := req.ToolSearch; s != nil {
			defs = append(defs, goai.Tool{Name: s.Name, Description: s.Description, InputSchema: s.InputSchema,
				ProviderDefinedType: s.ProviderDefinedType, ProviderDefinedOptions: s.ProviderDefinedOptions})
		}
		for _, t := range req.Tools {
			defs = append(defs, goai.Tool{Name: t.Name, Description: t.Description, InputSchema: t.Parameters, DeferLoading: t.Deferred})
		}
		opts = append(opts, goai.WithTools(defs...))
	}
	o := req.Options
	if o.MaxOutputTokens > 0 {
		opts = append(opts, goai.WithMaxOutputTokens(o.MaxOutputTokens))
	}
	if o.Temperature != nil {
		opts = append(opts, goai.WithTemperature(*o.Temperature))
	}
	if o.MaxRetries > 0 {
		opts = append(opts, goai.WithMaxRetries(o.MaxRetries))
	}
	if o.PromptCaching {
		opts = append(opts, goai.WithPromptCaching(true))
		if o.CacheTTL != "" {
			opts = append(opts, goai.WithCacheTTL(o.CacheTTL))
		}
	}
	po := map[string]any{}
	for k, v := range o.ProviderOptions {
		po[k] = v
	}
	if o.ThinkingOptions != nil {
		if req.ThinkingLevel != "" && req.ThinkingLevel != ThinkingOff {
			maps.Copy(po, o.ThinkingOptions(req.ThinkingLevel))
		}
	} else if !configuresReasoning(po) {
		for k, v := range defaultThinking(model, req.ThinkingLevel, o.MaxOutputTokens) {
			// Google's options share one key, so keep the app's own next to the default.
			if own, ok := po[k].(map[string]any); ok {
				both := maps.Clone(own)
				maps.Copy(both, v.(map[string]any))
				v = both
			}
			po[k] = v
		}
	}
	if len(po) > 0 {
		opts = append(opts, goai.WithProviderOptions(po))
	}

	ts, err := goai.StreamText(ctx, called, opts...)
	if err != nil {
		return finishWithError(ctx, msg, err, onEvent)
	}

	for chunk := range ts.Stream() {
		switch chunk.Type {
		case provider.ChunkText:
			appendText(&msg, provider.PartText, chunk.Text)
			onEvent(StreamEvent{Type: StreamTextDelta, Delta: chunk.Text, Partial: clonePtr(msg)})
		case provider.ChunkReasoning:
			appendText(&msg, provider.PartReasoning, chunk.Text)
			onEvent(StreamEvent{Type: StreamThinkingDelta, Delta: chunk.Text, Partial: clonePtr(msg)})
		case provider.ChunkToolCallStreamStart:
			if findToolPart(&msg, chunk.ToolCallID) == nil {
				msg.Content = append(msg.Content, Part{Type: provider.PartToolCall, ToolCallID: chunk.ToolCallID, ToolName: chunk.ToolName})
			}
			onEvent(StreamEvent{Type: StreamToolCallStart, ToolCallID: chunk.ToolCallID, ToolName: chunk.ToolName, Partial: clonePtr(msg)})
		case provider.ChunkToolCallDelta:
			onEvent(StreamEvent{Type: StreamToolCallDelta, ToolCallID: chunk.ToolCallID, ToolName: chunk.ToolName, Delta: chunk.ToolInput, Partial: clonePtr(msg)})
		case provider.ChunkToolCall:
			p := findToolPart(&msg, chunk.ToolCallID)
			if p == nil {
				msg.Content = append(msg.Content, Part{Type: provider.PartToolCall, ToolCallID: chunk.ToolCallID, ToolName: chunk.ToolName})
				p = &msg.Content[len(msg.Content)-1]
			}
			p.ToolInput = []byte(chunk.ToolInput)
			onEvent(StreamEvent{Type: StreamToolCallEnd, ToolCallID: chunk.ToolCallID, ToolName: chunk.ToolName, Partial: clonePtr(msg)})
		}
	}

	res := ts.Result()
	if err := ts.Err(); err != nil {
		return finishWithError(ctx, msg, err, onEvent)
	}
	// Canceling in the middle of a reply can end the stream without an error. Only a finish
	// reason says that the reply is complete.
	if err := ctx.Err(); err != nil && (res == nil || res.FinishReason == "") {
		return finishWithError(ctx, msg, err, onEvent)
	}
	if res != nil {
		// Prefer goai's replay-ready content (keeps reasoning signatures and tool metadata).
		if len(res.ResponseMessages) > 0 && len(res.ResponseMessages[0].Content) > 0 {
			msg.Content = res.ResponseMessages[0].Content
		}
		msg.Usage = res.TotalUsage
		if res.Response.Model != "" {
			msg.Model = res.Response.Model
		}
		if res.FinishReason == provider.FinishContentFilter {
			return finishWithError(ctx, msg, ErrContentFilter, onEvent)
		}
		msg.StopReason = mapFinish(res.FinishReason)
	}
	if len(msg.ToolCalls()) > 0 && msg.StopReason == StopStop {
		msg.StopReason = StopToolUse
	}
	if msg.StopReason == "" {
		msg.StopReason = StopStop
	}
	onEvent(StreamEvent{Type: StreamDone, Partial: clonePtr(msg)})
	return msg
}

func finishWithError(ctx context.Context, msg Message, err error, onEvent func(StreamEvent)) Message {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		msg.StopReason = StopAborted
		msg.ErrorMessage = "Request was aborted"
	} else {
		msg.StopReason = StopError
		msg.ErrorMessage = err.Error()
		msg.Err = err
	}
	onEvent(StreamEvent{Type: StreamError, Partial: clonePtr(msg)})
	return msg
}

func mapFinish(r provider.FinishReason) StopReason {
	switch r {
	case provider.FinishToolCalls:
		return StopToolUse
	case provider.FinishLength:
		return StopLength
	case provider.FinishError:
		return StopError
	default:
		return StopStop
	}
}

func appendText(m *Message, t provider.PartType, text string) {
	if n := len(m.Content); n > 0 && m.Content[n-1].Type == t {
		m.Content[n-1].Text += text
		return
	}
	m.Content = append(m.Content, Part{Type: t, Text: text})
}

func findToolPart(m *Message, id string) *Part {
	for i := range m.Content {
		if m.Content[i].Type == provider.PartToolCall && m.Content[i].ToolCallID == id {
			return &m.Content[i]
		}
	}
	return nil
}

func clonePtr(m Message) *Message {
	c := m
	c.Content = append([]Part(nil), m.Content...)
	return &c
}

// DefaultConvertToLLM keeps user, assistant and tool-result messages, drops custom messages,
// and merges consecutive tool results into one provider message.
func DefaultConvertToLLM(msgs []Message) []provider.Message { return convertToLLM(msgs, false) }

// ConvertWithFiles is DefaultConvertToLLM for LoopConfig.ToolResultFiles: the images and files of
// tool results follow them in a user message.
func ConvertWithFiles(msgs []Message) []provider.Message { return convertToLLM(msgs, true) }

func convertToLLM(msgs []Message, files bool) []provider.Message {
	out := make([]provider.Message, 0, len(msgs))
	// A result names the tool that ran; the vendor wants the name the model called (CallToolName).
	called := map[string]string{}
	// Every result of a turn has to come before anything else, so their files wait for the last.
	var waiting []Part
	flush := func() {
		if len(waiting) > 0 {
			out = append(out, provider.Message{Role: provider.RoleUser, Content: waiting})
			waiting = nil
		}
	}
	for _, m := range msgs {
		if m.Role == RoleUser || m.Role == RoleAssistant {
			flush()
		}
		switch m.Role {
		case RoleUser:
			out = append(out, provider.Message{Role: provider.RoleUser, Content: m.Content})
		case RoleAssistant:
			// Failed or aborted turns with no content would be rejected by most providers.
			content := m.Content
			if m.StopReason == StopError || m.StopReason == StopAborted {
				// Partial tool calls have no results and unsigned reasoning is rejected on replay:
				// keep only the text the user already saw.
				content = nil
				for _, p := range m.Content {
					if p.Type == provider.PartText && p.Text != "" {
						content = append(content, p)
					}
				}
			}
			if len(content) == 0 {
				continue
			}
			for _, p := range content {
				if p.Type == provider.PartToolCall {
					called[p.ToolCallID] = p.ToolName
				}
			}
			out = append(out, provider.Message{Role: provider.RoleAssistant, Content: content})
		case RoleToolResult:
			part := Part{
				Type:       provider.PartToolResult,
				ToolCallID: m.ToolCallID,
				ToolName:   cmp.Or(called[m.ToolCallID], m.ToolName),
				ToolOutput: toolOutputText(m, files),
			}
			if n := len(out); n > 0 && out[n-1].Role == provider.RoleTool {
				out[n-1].Content = append(out[n-1].Content, part)
			} else {
				out = append(out, provider.Message{Role: provider.RoleTool, Content: []Part{part}})
			}
			for _, p := range m.Content {
				if files && isFile(p) && hasData(p) {
					from := strings.TrimSpace("From the " + m.ToolName + " tool: " + p.Filename)
					waiting = append(waiting, Text(from), p)
				}
			}
		}
	}
	flush()
	return out
}

func isFile(p Part) bool  { return p.Type == provider.PartImage || p.Type == provider.PartFile }
func hasData(p Part) bool { return p.URL != "" || p.RemoteRef != nil }

// toolOutputText is the text of a result. Only here is it known whether the model gets the images
// and files too (files), so tools don't say it: a note stands in for each one it doesn't get.
func toolOutputText(m Message, files bool) string {
	var b strings.Builder
	add := func(s string) {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(s)
	}
	for _, p := range m.Content {
		switch {
		case p.Type == provider.PartText:
			add(p.Text)
		case isFile(p) && !(files && hasData(p)):
			add(fmt.Sprintf("[%s: you cannot see it]", cmp.Or(p.Filename, p.MediaType, string(p.Type))))
		}
	}
	s := b.String()
	if m.IsError && !strings.HasPrefix(s, "error") {
		s = "error: " + s
	}
	return s
}
