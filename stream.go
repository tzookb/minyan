package minyan

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"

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
	// Temperature is left out for models known to reject it: Claude from 4.7 on, GPT-6 and OpenAI's
	// earlier reasoning models.
	Temperature *float64
	MaxRetries  int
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
	r := &replyReader{msg: Message{Role: RoleAssistant, Timestamp: now()}, onEvent: onEvent}
	if model != nil {
		r.msg.Model = model.ModelID()
	}
	r.emit(StreamEvent{Type: StreamStart})
	if err := r.stream(ctx, model, req); err != nil {
		r.fail(ctx, err)
		r.emit(StreamEvent{Type: StreamError})
	} else {
		r.emit(StreamEvent{Type: StreamDone})
	}
	return r.msg
}

// replyReader builds an assistant message from the chunks of one model call.
type replyReader struct {
	msg     Message
	onEvent func(StreamEvent)
	// finish is the vendor's reason for ending the reply, or "" when the stream just stopped.
	finish provider.FinishReason
}

// emit reports ev together with a copy of the message so far.
func (r *replyReader) emit(ev StreamEvent) {
	ev.Partial = clonePtr(r.msg)
	r.onEvent(ev)
}

// stream makes the call and reads the whole reply into r.msg. After an error r.msg holds what had
// arrived.
func (r *replyReader) stream(ctx context.Context, model Model, req StreamRequest) error {
	if model == nil {
		return errors.New("no model configured")
	}
	if err := checkAttachments(model, req.Messages); err != nil {
		return err
	}
	if !takesTemperature(model.ModelID()) {
		req.Options.Temperature = nil
	}
	called := model // model itself still says which vendor it is
	if len(req.OutputSchema) > 0 {
		m, err := withOutput(model, req.OutputSchema, len(req.Tools) > 0)
		if err != nil {
			return err
		}
		called = m
	}
	options := providerOptions(model, req.ThinkingLevel, req.Options)
	dropping := dropOldThinking(model, options)
	res, err := r.call(ctx, called, goaiOptions(req, options))
	if dropping && rejectsDropping(err) {
		// Not every cloud that serves Claude has to know the setting.
		options = providerOptions(model, req.ThinkingLevel, req.Options)
		res, err = r.call(ctx, called, goaiOptions(req, options))
	}
	if err != nil {
		return err
	}
	return r.complete(ctx, res)
}

// call makes one request and reads its reply.
func (r *replyReader) call(ctx context.Context, model Model, opts []goai.Option) (*goai.TextResult, error) {
	ts, err := goai.StreamText(ctx, model, opts...)
	if err != nil {
		return nil, err
	}
	for chunk := range ts.Stream() {
		r.read(chunk)
	}
	res := ts.Result()
	return res, ts.Err()
}

// read adds one chunk to the message.
func (r *replyReader) read(chunk provider.StreamChunk) {
	// goai's result can't be asked for the reason: OpenAI-style vendors and Gemini give it before the
	// last chunk, and goai then overwrites it with that chunk's empty one.
	r.finish = cmp.Or(chunk.FinishReason, r.finish)

	switch chunk.Type {
	case provider.ChunkText:
		appendText(&r.msg, provider.PartText, chunk.Text)
		r.emit(StreamEvent{Type: StreamTextDelta, Delta: chunk.Text})
	case provider.ChunkReasoning:
		appendText(&r.msg, provider.PartReasoning, chunk.Text)
		r.emit(StreamEvent{Type: StreamThinkingDelta, Delta: chunk.Text})
	case provider.ChunkToolCallStreamStart:
		toolPart(&r.msg, chunk)
		r.emit(StreamEvent{Type: StreamToolCallStart, ToolCallID: chunk.ToolCallID, ToolName: chunk.ToolName})
	case provider.ChunkToolCallDelta:
		r.emit(StreamEvent{Type: StreamToolCallDelta, ToolCallID: chunk.ToolCallID, ToolName: chunk.ToolName, Delta: chunk.ToolInput})
	case provider.ChunkToolCall:
		toolPart(&r.msg, chunk).ToolInput = []byte(chunk.ToolInput)
		r.emit(StreamEvent{Type: StreamToolCallEnd, ToolCallID: chunk.ToolCallID, ToolName: chunk.ToolName})
	}
}

// complete takes over what goai collected and decides how the reply ended.
func (r *replyReader) complete(ctx context.Context, res *goai.TextResult) error {
	if res != nil {
		// Prefer goai's replay-ready content (keeps reasoning signatures and tool metadata).
		if len(res.ResponseMessages) > 0 && len(res.ResponseMessages[0].Content) > 0 {
			r.msg.Content = res.ResponseMessages[0].Content
		}
		r.msg.Usage = res.TotalUsage
		r.msg.Model = cmp.Or(res.Response.Model, r.msg.Model)
	}
	switch r.finish {
	case "":
		// Canceling, or a connection closed halfway, can end the stream without an error.
		return cmp.Or(ctx.Err(), ErrIncompleteReply)
	case provider.FinishContentFilter:
		return ErrContentFilter
	case provider.FinishError:
		return errVendorFailed
	case provider.FinishLength:
		r.msg.StopReason = StopLength
	case provider.FinishToolCalls:
		r.msg.StopReason = StopToolUse
	default:
		r.msg.StopReason = StopStop
		if len(r.msg.ToolCalls()) > 0 {
			r.msg.StopReason = StopToolUse
		}
	}
	return nil
}

// fail records err as the end of the message.
func (r *replyReader) fail(ctx context.Context, err error) {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		r.msg.StopReason, r.msg.ErrorMessage = StopAborted, "Request was aborted"
		return
	}
	r.msg.StopReason, r.msg.ErrorMessage, r.msg.Err = StopError, err.Error(), err
}

// goaiOptions translates req into the options of goai.StreamText, with the provider options to send.
func goaiOptions(req StreamRequest, providerOptions map[string]any) []goai.Option {
	o := req.Options
	messages := req.Messages
	if o.PromptCaching {
		messages = CacheBreakpoints(messages, o.CacheTTL)
	}
	opts := []goai.Option{goai.WithMessages(messages...), goai.WithMaxSteps(1)}
	if req.SystemPrompt != "" {
		opts = append(opts, goai.WithSystem(req.SystemPrompt))
	}
	if len(req.Tools) > 0 {
		opts = append(opts, goai.WithTools(goaiTools(req)...))
	}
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
	if len(providerOptions) > 0 {
		opts = append(opts, goai.WithProviderOptions(providerOptions))
	}
	return opts
}

func goaiTools(req StreamRequest) []goai.Tool {
	defs := make([]goai.Tool, 0, len(req.Tools)+1)
	if s := req.ToolSearch; s != nil {
		defs = append(defs, goai.Tool{Name: s.Name, Description: s.Description, InputSchema: s.InputSchema,
			ProviderDefinedType: s.ProviderDefinedType, ProviderDefinedOptions: s.ProviderDefinedOptions})
	}
	for _, t := range req.Tools {
		defs = append(defs, goai.Tool{Name: t.Name, Description: t.Description, InputSchema: t.Parameters, DeferLoading: t.Deferred})
	}
	return defs
}

func appendText(m *Message, t provider.PartType, text string) {
	if n := len(m.Content); n > 0 && m.Content[n-1].Type == t {
		m.Content[n-1].Text += text
		return
	}
	m.Content = append(m.Content, Part{Type: t, Text: text})
}

// toolPart returns the part of the tool call that chunk belongs to, adding it when it is new. The
// pointer is only valid until the next part is added.
func toolPart(m *Message, chunk provider.StreamChunk) *Part {
	for i := range m.Content {
		if p := &m.Content[i]; p.Type == provider.PartToolCall && p.ToolCallID == chunk.ToolCallID {
			return p
		}
	}
	m.Content = append(m.Content, Part{Type: provider.PartToolCall, ToolCallID: chunk.ToolCallID, ToolName: chunk.ToolName})
	return &m.Content[len(m.Content)-1]
}

func clonePtr(m Message) *Message {
	c := m
	c.Content = append([]Part(nil), m.Content...)
	return &c
}
