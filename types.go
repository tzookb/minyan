// Package minyan builds AI agents: a model, a loop that runs its tools, and hooks for everything in between.
//
//	a := minyan.Define(model).System("Be brief.").Tools(weather).New()
//	reply, err := a.Prompt(ctx, "Do I need an umbrella in Lisbon?")
//	fmt.Println(reply.Text())
//
// Start with Define, Agent.Prompt and NewTool. New takes the same settings as a struct. Agent.Subscribe shows a run as it happens, LoopConfig
// and Plugin change what it does. Agent keeps the transcript for you; RunLoop is the bare loop.
//
// The LLM layer is goai, so any goai provider supplies the Model.
package minyan

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/zendev-sh/goai/provider"
)

// Model is a language model from any goai provider, for example anthropic.Chat("claude-opus-5-6").
type Model = provider.LanguageModel

// Part is one piece of a message. Build one with Text, Image or File.
type Part = provider.Part

// Role of a transcript message.
type Role string

const (
	RoleUser       Role = "user"
	RoleAssistant  Role = "assistant"
	RoleToolResult Role = "toolResult"
	// RoleCustom marks app-defined messages (notifications, artifacts, ...). ConvertToLLM decides
	// whether and how they reach the model; the default converter drops them. The loop adds one
	// itself for each compaction, see CompactionType, and for approvals, see ApprovalRequestType.
	RoleCustom Role = "custom"
)

// StopReason of an assistant message.
type StopReason string

const (
	StopStop    StopReason = "stop"
	StopToolUse StopReason = "toolUse"
	StopLength  StopReason = "length"
	StopError   StopReason = "error"
	StopAborted StopReason = "aborted"
)

// ThinkingLevel is a provider-neutral reasoning level. The default stream function turns it into the
// options of the model's vendor; see StreamOptions.ThinkingOptions to choose them yourself. Empty and
// ThinkingOff send nothing, which leaves it to the model: some always reason.
type ThinkingLevel string

const (
	ThinkingOff     ThinkingLevel = "off"
	ThinkingMinimal ThinkingLevel = "minimal"
	ThinkingLow     ThinkingLevel = "low"
	ThinkingMedium  ThinkingLevel = "medium"
	ThinkingHigh    ThinkingLevel = "high"
)

// Message is one transcript entry. Content reuses goai parts so assistant messages replay
// provider-native metadata (reasoning signatures, thought signatures) unchanged.
type Message struct {
	// ID names the message in its transcript and ParentID the message before it, "" for the first.
	// The agent sets both when it adds the message, so they are there on message_end but not while
	// a reply is streaming. They are never sent to the model.
	ID       string `json:"id,omitempty"`
	ParentID string `json:"parentId,omitempty"`

	Role    Role  `json:"role"`
	Content Parts `json:"content,omitempty"`

	// Assistant fields.
	StopReason   StopReason `json:"stopReason,omitempty"`
	ErrorMessage string     `json:"errorMessage,omitempty"`
	// Err is the error behind ErrorMessage, for errors.As with *APIError. It is not saved: a message
	// loaded from JSON has only the text.
	Err   error          `json:"-"`
	Usage provider.Usage `json:"usage,omitempty"`
	Model string         `json:"model,omitempty"`

	// Tool result fields.
	ToolCallID string `json:"toolCallId,omitempty"`
	ToolName   string `json:"toolName,omitempty"`
	IsError    bool   `json:"isError,omitempty"`
	Details    any    `json:"details,omitempty"`
	DurationMs *int64 `json:"durationMs,omitempty"`

	// Custom message fields.
	CustomType string `json:"customType,omitempty"`
	Data       any    `json:"data,omitempty"`

	Timestamp int64 `json:"timestamp"`
}

// Text concatenates text parts.
func (m Message) Text() string {
	var b strings.Builder
	for _, p := range m.Content {
		if p.Type == provider.PartText {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// ToolCalls returns the tool calls the loop has to run, in source order, as the model wrote them:
// a tool run through CallToolName is listed as a CallToolName call. Calls the vendor already ran
// itself, such as web search, stay in Content but are not listed.
func (m Message) ToolCalls() []ToolCall {
	var out []ToolCall
	for _, p := range m.Content {
		if p.Type == provider.PartToolCall && !isServerCall(p) {
			out = append(out, ToolCall{ID: p.ToolCallID, Name: p.ToolName, Arguments: p.ToolInput})
		}
	}
	return out
}

// User builds a user message: a text, then any attachments made with Image or File. An empty text
// is left out.
func User(text string, attachments ...Part) Message {
	return Message{Role: RoleUser, Content: content(text, attachments), Timestamp: now()}
}

// Assistant builds a finished assistant message, for example to start an agent from a
// conversation held elsewhere. An empty text is left out.
func Assistant(text string, parts ...Part) Message {
	return Message{Role: RoleAssistant, Content: content(text, parts), StopReason: StopStop, Timestamp: now()}
}

func content(text string, parts []Part) Parts {
	if text == "" {
		return parts
	}
	return append(Parts{Text(text)}, parts...)
}

// ToolCall is a single tool-call block from an assistant message.
type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ToolResult is the final or partial result produced by a tool.
type ToolResult struct {
	// Content returned to the model. Text parts only are guaranteed to reach every provider.
	Content Parts `json:"content"`
	// Details for logs and UI rendering; never sent to the model.
	Details any `json:"details,omitempty"`
	// IsError reports a failure without returning an error, keeping Details for the UI.
	IsError bool `json:"isError,omitempty"`
	// Terminate hints that the agent should stop after the current tool batch. Early termination
	// only happens when every result in the batch sets it.
	Terminate bool `json:"terminate,omitempty"`
}

// TextResult is a result with a text for the model and details for your logs and UI. A NewTool
// function without details can return the text itself.
func TextResult(text string, details any) ToolResult {
	return ToolResult{Content: Parts{Text(text)}, Details: details}
}

// ExecutionMode controls how tool calls of one assistant message run.
type ExecutionMode string

const (
	Parallel   ExecutionMode = "parallel"
	Sequential ExecutionMode = "sequential"
)

// Tool is a function the model can call.
type Tool struct {
	Name        string
	Label       string
	Description string
	// Parameters is a JSON Schema object. Arguments are validated against it before Execute.
	Parameters json.RawMessage
	// PrepareArguments is an optional compatibility shim applied to raw arguments before validation.
	PrepareArguments func(json.RawMessage) json.RawMessage
	// Deferred keeps the definition out of the model's context until a tool search finds it. The
	// search is the vendor's when LoopConfig.NativeToolSearch provides one, else the loop adds a
	// ToolSearchName tool; see LoopConfig.DeferredLoading.
	Deferred bool
	// ExecutionMode overrides the loop's mode for this tool. Empty uses the loop default.
	ExecutionMode ExecutionMode
	// NeedsApproval decides, by the arguments of a call, whether a person has to approve it first. The
	// run then ends with ErrNeedsApproval, and Agent.Resume goes on. It is asked after the
	// BeforeToolCall hooks. Nil never asks. RequireApproval and RequireApprovalWhen set it.
	NeedsApproval func(ctx context.Context, args json.RawMessage) bool
	// PromptSnippet and PromptGuidelines are optional text for the system prompt. The loop never
	// adds them itself; prompt.Build uses them when you pass the tool in prompt.Options.Tools.
	PromptSnippet    string
	PromptGuidelines []string
	// Execute runs the call. Return an error or a result with IsError; do not only describe the
	// failure in Content. onUpdate streams partial results and is ignored after Execute returns.
	Execute func(ctx context.Context, toolCallID string, args json.RawMessage, onUpdate func(ToolResult)) (ToolResult, error)
}

// BeforeToolCallResult blocks a call when Block is set. A non-nil Args replaces the call's
// arguments for execution (not re-validated).
type BeforeToolCallResult struct {
	Block     bool
	Reason    string
	Terminate bool
	Args      json.RawMessage
}

// Block is what a BeforeToolCallHook returns to stop a call. The model is told the reason.
func Block(reason string) *BeforeToolCallResult {
	return &BeforeToolCallResult{Block: true, Reason: reason}
}

// BeforeToolCallHook runs before a tool executes. Return nil to leave the call unchanged.
type BeforeToolCallHook func(ctx context.Context, c ToolCallContext) *BeforeToolCallResult

// AfterToolCallHook runs after a tool executes. Return nil to leave the result unchanged.
type AfterToolCallHook func(ctx context.Context, c ToolCallContext) *AfterToolCallResult

// ToolCallFn runs one tool call. call.Arguments are the final ones, after the BeforeToolCall hooks.
type ToolCallFn func(ctx context.Context, call ToolCall, onUpdate func(ToolResult)) (ToolResult, error)

// TransformContextHook rewrites the messages sent to the model. It must not modify msgs in place.
type TransformContextHook func(ctx context.Context, msgs []Message) []Message

// GetMessagesHook returns queued messages to inject (steering or follow-up), or nil.
type GetMessagesHook func() []Message

// FinishTurnHook runs at the end of every turn and may continue or end the run.
type FinishTurnHook func(ctx context.Context, t TurnContext) TurnDecision

// PrepareNextTurnHook may replace runtime state before the next turn. Return nil for no change.
type PrepareNextTurnHook func(t TurnContext) *TurnUpdate

// AfterToolCallResult overrides fields of an executed result; nil fields keep the original.
type AfterToolCallResult struct {
	Content   Parts
	Details   any
	IsError   *bool
	Terminate *bool
}

// ToolCallContext is passed to the tool hooks.
type ToolCallContext struct {
	AssistantMessage Message
	ToolCall         ToolCall
	Args             json.RawMessage
	Context          *Context
	// Result and IsError are set for AfterToolCall only.
	Result  ToolResult
	IsError bool
}

// TurnContext is passed to FinishTurn and PrepareNextTurn.
type TurnContext struct {
	Message     Message
	ToolResults []Message
	Context     *Context
	NewMessages []Message
	// Decision is the decision the earlier FinishTurn hooks reached. FinishTurn only.
	Decision TurnDecision
}

// TurnDecision is returned by FinishTurn.
type TurnDecision string

const (
	TurnDefault  TurnDecision = ""
	TurnContinue TurnDecision = "continue"
	TurnEnd      TurnDecision = "end"
)

// TurnUpdate replaces runtime state before the next turn.
type TurnUpdate struct {
	Context       *Context
	Messages      []Message
	Model         Model
	ThinkingLevel ThinkingLevel
}

// Context is the snapshot the loop works on.
type Context struct {
	SystemPrompt string
	Messages     []Message
	Tools        []Tool
}

// LoopConfig configures one run of the loop: model, stream options and hooks.
type LoopConfig struct {
	Model         Model
	ThinkingLevel ThinkingLevel
	// Stream calls the model. Defaults to GoaiStream.
	Stream StreamFn
	// StreamOptions are passed through to the stream function (max tokens, provider options, ...).
	StreamOptions StreamOptions

	// ConvertToLLM converts transcript messages to provider messages before each call.
	// Defaults to DefaultConvertToLLM.
	ConvertToLLM func([]Message) []provider.Message
	// ToolResultFiles sends the model the images and files in tool results, not only the text. Set
	// it when the model takes them. goai's tool results are text, so they follow the results in a
	// user message. A ConvertToLLM of your own has to do this itself; see ConvertWithFiles.
	ToolResultFiles bool
	// Compaction replaces older messages with a summary when the conversation gets too long for
	// the model. It is off until ContextWindow is set.
	Compaction Compaction
	// TransformContext hooks run in order before ConvertToLLM (pruning, injection). They get the
	// messages as the latest compaction left them, starting with its summary.
	// Each hook gets the messages the hook before it returned.
	TransformContext []TransformContextHook

	// GetSteeringMessages and GetFollowUpMessages are polled in order and their messages are
	// joined. Agent adds its own Steer and FollowUp queues ahead of these.
	GetSteeringMessages []GetMessagesHook
	GetFollowUpMessages []GetMessagesHook

	// NativeToolSearch returns the vendor's own search tool for deferred tools, or nil when the
	// model has none. It is asked before every model call, so it follows model changes. The
	// definition must match the model's provider; goai can carry it for Anthropic models. Nil uses
	// the loop's own search.
	NativeToolSearch func(Model) *provider.ToolDefinition
	// DeferredLoading is how the loop's own search makes found tools callable. Empty is
	// LoadInResult. It is not used with native search.
	DeferredLoading DeferredLoading
	// SearchTools replaces the keyword ranking of the loop's own search, for example with
	// embeddings. It is not used with native search.
	SearchTools SearchToolsFunc

	// MaxTurns is how many replies the model may write in one run; 0 is no limit. Tool calls of the
	// last one still run. If the run would then go on for their results or for TurnContinue, it
	// ends with ErrMaxTurns. If the last reply was a finished answer, it ends without an error.
	// Either way queued messages stay queued. Every Prompt and Continue counts from zero. Calls
	// that write compaction summaries, and requests they make room for, don't count.
	MaxTurns int

	ToolExecution ExecutionMode
	// BeforeToolCall hooks run in order. The first hook that blocks wins and the rest are
	// skipped. A hook that rewrites Args passes them on to the hooks after it.
	BeforeToolCall []BeforeToolCallHook
	// AfterToolCall hooks run in order. Each hook sees the result as the hooks before it left
	// it; when two hooks override the same field, the later one wins.
	AfterToolCall []AfterToolCallHook
	// WrapToolCall wraps the execution of a tool, between the BeforeToolCall and AfterToolCall
	// hooks. Unlike those it can change the ctx the tool runs with, for example to set a deadline or
	// a trace span, and call the tool again or not at all. It is asked once for every call that gets
	// to run, so not for blocked ones. Calls can run in parallel.
	WrapToolCall func(next ToolCallFn) ToolCallFn

	// FinishTurn hooks all run, in order; none is skipped. TurnEnd from any hook wins, then
	// TurnContinue. Each hook sees the decision so far in TurnContext.Decision. A turn with calls that
	// need approval is only finished when Resume has run them.
	FinishTurn []FinishTurnHook
	// PrepareNextTurn hooks run in order. A later hook sees the Context an earlier one set.
	// Messages from all hooks are joined; for Context, Model and ThinkingLevel the later one wins.
	PrepareNextTurn []PrepareNextTurnHook

	// outputSchema is the shape of the replies, set by PromptAs.
	outputSchema json.RawMessage
}

// Event is emitted by the loop. Type is one of the Event* constants.
type Event struct {
	Type EventType `json:"type"`

	Message     *Message  `json:"message,omitempty"`
	Messages    []Message `json:"messages,omitempty"`
	ToolResults []Message `json:"toolResults,omitempty"`

	// message_update
	AssistantEvent *StreamEvent `json:"assistantMessageEvent,omitempty"`

	// tool_execution_*
	ToolCallID    string          `json:"toolCallId,omitempty"`
	ToolName      string          `json:"toolName,omitempty"`
	Args          json.RawMessage `json:"args,omitempty"`
	PartialResult *ToolResult     `json:"partialResult,omitempty"`
	Result        *ToolResult     `json:"result,omitempty"`
	IsError       bool            `json:"isError,omitempty"`
	DurationMs    *int64          `json:"durationMs,omitempty"`

	// compaction_*
	Compaction *CompactionInfo `json:"compaction,omitempty"`
}

// TextDelta is the piece of the reply that just arrived, or "" for any other event. Printing it on
// every event prints the reply as it is written.
func (e Event) TextDelta() string { return e.delta(StreamTextDelta) }

// ThinkingDelta is the piece of the model's reasoning that just arrived, or "" for any other event.
func (e Event) ThinkingDelta() string { return e.delta(StreamThinkingDelta) }

func (e Event) delta(kind string) string {
	if e.AssistantEvent == nil || e.AssistantEvent.Type != kind {
		return ""
	}
	return e.AssistantEvent.Delta
}

// EventType says what an Event is about.
type EventType string

const (
	EventAgentStart    EventType = "agent_start"
	EventAgentEnd      EventType = "agent_end"
	EventTurnStart     EventType = "turn_start"
	EventTurnEnd       EventType = "turn_end"
	EventMessageStart  EventType = "message_start"
	EventMessageUpdate EventType = "message_update"
	EventMessageEnd    EventType = "message_end"
	EventToolStart     EventType = "tool_execution_start"
	EventToolUpdate    EventType = "tool_execution_update"
	EventToolEnd       EventType = "tool_execution_end"
	// The compaction message itself is announced with message events in between.
	EventCompactionStart EventType = "compaction_start"
	EventCompactionEnd   EventType = "compaction_end"
)

// EventSink receives loop events. It runs on the loop goroutine (or a tool goroutine for
// tool_execution_update/end in parallel mode) and must be safe for that.
type EventSink func(Event)

func now() int64 { return time.Now().UnixMilli() }
