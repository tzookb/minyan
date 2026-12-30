package minyan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/zendev-sh/goai"
	"github.com/zendev-sh/goai/provider"
)

// CompactionType is the CustomType of the message that records a compaction. Its Data is a
// CompactionData. The messages it replaces stay in the transcript; the model is sent the summary,
// the messages from FirstKeptID on, and everything after the compaction.
const CompactionType = "compaction"

const (
	defaultReserveTokens    = 16_384
	defaultKeepRecentTokens = 20_000
	// maxSummarizedResult caps how much of one tool result the summarizer reads, in characters.
	maxSummarizedResult = 2000
	// attachmentTokens is the estimate for an image or file.
	attachmentTokens = 1200
)

// ErrNothingToCompact is returned by Agent.Compact when the conversation is no longer than what
// a compaction keeps.
var ErrNothingToCompact = errors.New("nothing to compact: the conversation is too short")

// Compaction configures how long conversations are kept inside the model's context window: older
// messages are replaced by a summary the model writes.
type Compaction struct {
	// ContextWindow is the size of the model's context window in tokens. With it set, the loop
	// compacts before a model call that comes within ReserveTokens of it, and compacts and
	// retries once when the provider rejects a request as too long. Zero turns both off;
	// Agent.Compact still works. If you change models, use the smallest window among them.
	ContextWindow int
	// ReserveTokens is the room left for the reply. Default 16384, at most half the window.
	ReserveTokens int
	// KeepRecentTokens is about how much of the end of the conversation is kept word for word.
	// Default 20000, at most half of what fits.
	KeepRecentTokens int
	// Instructions tell the summarizer what to focus on, on top of the built-in prompt.
	Instructions string
	// Model writes the summaries. Nil uses the model of the run.
	Model Model
}

func (o Compaction) withDefaults() Compaction {
	if o.ReserveTokens <= 0 {
		o.ReserveTokens = defaultReserveTokens
	}
	if o.KeepRecentTokens <= 0 {
		o.KeepRecentTokens = defaultKeepRecentTokens
	}
	if o.ContextWindow > 0 {
		o.ReserveTokens = min(o.ReserveTokens, o.ContextWindow/2)
		o.KeepRecentTokens = min(o.KeepRecentTokens, (o.ContextWindow-o.ReserveTokens)/2)
	}
	return o
}

// CompactionReason says why a compaction ran.
type CompactionReason string

const (
	CompactThreshold CompactionReason = "threshold" // the context came close to the window
	CompactOverflow  CompactionReason = "overflow"  // the provider rejected the request as too long
	CompactManual    CompactionReason = "manual"    // Agent.Compact
)

// CompactionData is the Data of a CompactionType message.
type CompactionData struct {
	Summary string `json:"summary"`
	// FirstKeptID is the first message that is still sent word for word.
	FirstKeptID string           `json:"firstKeptId"`
	Reason      CompactionReason `json:"reason"`
	// TokensBefore is the estimated size of the context that was compacted.
	TokensBefore int `json:"tokensBefore"`
	// Tools are the deferred tools found before the cut. They stay loaded.
	Tools []string `json:"tools,omitempty"`
}

// CompactionInfo is set on compaction_start and compaction_end events.
type CompactionInfo struct {
	Reason       CompactionReason `json:"reason"`
	TokensBefore int              `json:"tokensBefore"`
	// Error is set on compaction_end when no summary was made. The conversation is unchanged.
	Error string `json:"error,omitempty"`
}

func isCompaction(m Message) bool { return m.Role == RoleCustom && m.CustomType == CompactionType }

// compactionData also accepts the map that Data becomes after a JSON round trip.
func compactionData(m Message) (CompactionData, bool) {
	if !isCompaction(m) {
		return CompactionData{}, false
	}
	d, ok := m.Data.(CompactionData)
	if !ok {
		b, err := json.Marshal(m.Data)
		if err != nil || json.Unmarshal(b, &d) != nil {
			return CompactionData{}, false
		}
	}
	return d, d.Summary != ""
}

// LoadRecent reads a saved conversation from its newest message back, only as far as the model needs,
// and returns what it read in transcript order, for Options.Messages. That is everything from the
// FirstKeptID of the latest compaction on, or the whole conversation when it was never compacted.
// An agent started with it sends the model the same as one started with every message.
//
// newestFirst is typically a query sorted by descending position; it is not read any further than
// needed. An error from it ends the reading and is returned.
//
// The agent's Messages then starts at the oldest message returned here. Append new messages to your
// storage as they arrive (message_end) rather than replacing the conversation with Messages.
func LoadRecent(newestFirst iter.Seq2[Message, error]) ([]Message, error) {
	var out []Message
	firstKept := ""
	for m, err := range newestFirst {
		if err != nil {
			return nil, err
		}
		out = append(out, m)
		if firstKept == "" {
			// Only the latest one counts: older compactions are part of its summary.
			if d, ok := compactionData(m); ok {
				firstKept = d.FirstKeptID
			}
		} else if m.ID == firstKept {
			break
		}
	}
	slices.Reverse(out)
	return out, nil
}

// compacted is a transcript as its latest compaction leaves it.
type compacted struct {
	marker *Message // the latest compaction, or nil
	data   CompactionData
	live   []Message // the messages still sent, without compaction messages
	after  int       // index in live of the first message after the compaction
}

func readCompaction(msgs []Message) compacted {
	at := -1
	var c compacted
	for i := len(msgs) - 1; i >= 0; i-- {
		if d, ok := compactionData(msgs[i]); ok {
			at, c.data, c.marker = i, d, &msgs[i]
			break
		}
	}
	first := 0
	if at >= 0 {
		// A first message that is gone leaves the summary and what came after it.
		first = at
		if i := slices.IndexFunc(msgs[:at], func(m Message) bool { return m.ID != "" && m.ID == c.data.FirstKeptID }); i >= 0 {
			first = i
		}
	}
	for i := first; i < len(msgs); i++ {
		if i == at {
			c.after = len(c.live)
		}
		if !isCompaction(msgs[i]) {
			c.live = append(c.live, msgs[i])
		}
	}
	return c
}

// modelView is what the model is sent of a transcript: all of it, or after a compaction the
// summary, as a user message, and the messages since. msgs is not modified.
func modelView(msgs []Message, tools []Tool, cfg LoopConfig) []Message {
	c := readCompaction(msgs)
	if c.marker == nil {
		return msgs
	}
	var b strings.Builder
	b.WriteString("The earlier part of this conversation was replaced by this summary:\n\n<summary>\n" + c.data.Summary + "\n</summary>")
	if searchesInResult(tools, cfg) {
		// The search results that held these definitions are gone.
		first := true
		for _, name := range c.data.Tools {
			t, ok := findTool(tools, name)
			if !ok || !t.Deferred {
				continue
			}
			if first {
				b.WriteString("\n\nTools you already found. Run them with " + CallToolName + ":\n")
				first = false
			}
			b.WriteString("\n" + definitionLine(t))
		}
	}
	summary := User(b.String())
	summary.ID, summary.ParentID, summary.Timestamp = c.marker.ID, c.marker.ParentID, c.marker.Timestamp
	// loadedTools reads the names back from here.
	summary.CustomType, summary.Data = CompactionType, c.data
	return append([]Message{summary}, c.live...)
}

// searchesInResult reports whether found tools are only defined in search results.
func searchesInResult(tools []Tool, cfg LoopConfig) bool {
	return len(deferredTools(tools)) > 0 && cfg.DeferredLoading != LoadInToolList &&
		(cfg.NativeToolSearch == nil || cfg.NativeToolSearch(cfg.Model) == nil)
}

// contextTokens estimates the size of the next request: what the provider counted for the last
// reply, plus an estimate of the messages since. A reply from before the latest compaction
// counted messages that are gone, so without a newer one everything is estimated.
func contextTokens(c *Context, cfg LoopConfig) int {
	v := readCompaction(c.Messages)
	tokens := 0
	for i := len(v.live) - 1; i >= v.after; i-- {
		m := v.live[i]
		if m.Role == RoleAssistant && m.StopReason != StopError && m.StopReason != StopAborted {
			// goai counts cached input apart from InputTokens, and not in every TotalTokens.
			u := m.Usage
			if n := u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens; n > 0 {
				return tokens + n + u.OutputTokens
			}
		}
		tokens += estimateTokens(m)
	}
	tokens = len(c.SystemPrompt) / 4
	for _, m := range modelView(c.Messages, c.Tools, cfg) {
		tokens += estimateTokens(m)
	}
	for _, t := range c.Tools {
		if !t.Deferred {
			tokens += (len(t.Name) + len(t.Description) + len(t.Parameters)) / 4
		}
	}
	return tokens
}

// estimateTokens counts four bytes as a token.
func estimateTokens(m Message) int {
	if m.Role == RoleCustom {
		return 0
	}
	n, attachments := 0, 0
	for _, p := range m.Content {
		n += len(p.Text) + len(p.ToolName) + len(p.ToolInput) + len(p.ToolOutput)
		if p.Type == provider.PartImage || p.Type == provider.PartFile {
			attachments++
		}
	}
	return (n+3)/4 + attachments*attachmentTokens
}

// cutPoint is the index of the first message to keep so that about keep tokens remain, or 0 when
// there is nothing before it to summarize. The kept part never starts with a tool result: its
// call would be missing.
func cutPoint(msgs []Message, keep int) int {
	starts := func(i int) bool {
		m := msgs[i]
		// A failed reply holds nothing worth keeping, least of all instead of what led to it.
		return m.Role == RoleUser || m.Role == RoleAssistant && m.StopReason != StopError && m.StopReason != StopAborted
	}
	cut, tokens := 0, 0
	for i := len(msgs) - 1; i >= 0; i-- {
		tokens += estimateTokens(msgs[i])
		if tokens < keep {
			continue
		}
		for cut = i; cut < len(msgs) && !starts(cut); cut++ {
		}
		if cut == len(msgs) { // the last results alone are over the budget: keep their call too
			for cut = i; cut > 0 && !starts(cut); cut-- {
			}
		}
		break
	}
	if !slices.ContainsFunc(msgs[:cut], func(m Message) bool { return m.Role != RoleCustom }) {
		return 0
	}
	return cut
}

func shouldCompact(c *Context, cfg LoopConfig) bool {
	o := cfg.Compaction.withDefaults()
	return o.ContextWindow > 0 && contextTokens(c, cfg) > o.ContextWindow-o.ReserveTokens
}

func isOverflow(m Message) bool {
	var tooLong *ContextOverflowError
	return m.StopReason == StopError && (errors.As(m.Err, &tooLong) || goai.IsOverflow(m.ErrorMessage))
}

// compact summarizes the older part of c and appends the compaction message. On an error c is
// unchanged. When there is nothing to compact it emits no events.
func compact(ctx context.Context, c *Context, cfg LoopConfig, reason CompactionReason, instructions string, emit EventSink) (Message, error) {
	o := cfg.Compaction.withDefaults()
	v := readCompaction(c.Messages)
	cut := cutPoint(v.live, o.KeepRecentTokens)
	if cut == 0 {
		return Message{}, ErrNothingToCompact
	}
	info := CompactionInfo{Reason: reason, TokensBefore: contextTokens(c, cfg)}
	emit(Event{Type: EventCompactionStart, Compaction: &info})

	reply, err := summarize(ctx, v.live[:cut], v.data.Summary, cfg, instructions)
	if err != nil {
		failed := info
		failed.Error = err.Error()
		emit(Event{Type: EventCompactionEnd, Compaction: &failed})
		return Message{}, err
	}

	// The view starts with the tools an earlier compaction carried over.
	old := modelView(c.Messages, c.Tools, cfg)
	old = old[:len(old)-len(v.live)+cut]
	m := Message{
		Role:       RoleCustom,
		CustomType: CompactionType,
		Data: CompactionData{
			Summary:      strings.TrimSpace(reply.Text()),
			FirstKeptID:  v.live[cut].ID,
			Reason:       reason,
			TokensBefore: info.TokensBefore,
			Tools:        loadedTools(old, deferredTools(c.Tools), true),
		},
		Model:     reply.Model,
		Usage:     reply.Usage,
		Timestamp: now(),
	}
	link(&m, lastID(c.Messages))
	c.Messages = append(c.Messages, m)
	emit(Event{Type: EventMessageStart, Message: &m})
	emit(Event{Type: EventMessageEnd, Message: &m})
	emit(Event{Type: EventCompactionEnd, Compaction: &info})
	return m, nil
}

const summarySystemPrompt = `You write summaries of conversations between a user and an AI assistant. Another assistant will continue the conversation from your summary alone, without seeing the messages it covers. Do not continue the conversation and do not answer questions in it. Reply with the summary only.`

const summaryPrompt = `Summarize the conversation above so that the work can continue from the summary. Use these sections:

## Goal
What the user wants, in every part of the conversation.

## Constraints and preferences
What the user asked for or ruled out about how it is done.

## Progress
What is done, what is in progress, and what is blocked and why.

## Key decisions
Each decision with its reason in a few words.

## Next steps
What should happen next, in order.

## Critical context
Facts, results and references needed to continue.

Write "(none)" in a section that has nothing. Be concise, but copy names, paths, identifiers, numbers and error messages exactly.`

const updatePrompt = `

The conversation above continues from the summary in <previous-summary>. Write one new summary that covers both: keep what still matters from the previous summary, move finished work to done, and drop what no longer applies.`

// summarize asks the model for a summary of msgs, building on the previous summary if there is one.
func summarize(ctx context.Context, msgs []Message, previous string, cfg LoopConfig, instructions string) (Message, error) {
	var b strings.Builder
	b.WriteString("<conversation>\n" + conversationText(cfg.ConvertToLLM(msgs)) + "\n</conversation>\n\n")
	if previous != "" {
		b.WriteString("<previous-summary>\n" + previous + "\n</previous-summary>\n\n")
	}
	b.WriteString(summaryPrompt)
	if previous != "" {
		b.WriteString(updatePrompt)
	}
	for _, s := range []string{cfg.Compaction.Instructions, instructions} {
		if s != "" {
			b.WriteString("\n\nAlso follow this: " + s)
		}
	}

	model := cfg.Compaction.Model
	if model == nil {
		model = cfg.Model
	}
	options := cfg.StreamOptions
	options.PromptCaching = false // this prompt is never sent again
	options.MaxOutputTokens = 0   // a limit meant for replies could cut the summary off
	reply := cfg.Stream(ctx, model, StreamRequest{
		SystemPrompt:  summarySystemPrompt,
		Messages:      []provider.Message{{Role: provider.RoleUser, Content: []Part{{Type: provider.PartText, Text: b.String()}}}},
		ThinkingLevel: cfg.ThinkingLevel,
		Options:       options,
	}, func(StreamEvent) {})

	switch {
	case reply.StopReason == StopError || reply.StopReason == StopAborted:
		if reply.Err != nil {
			return Message{}, fmt.Errorf("compaction failed: %w", reply.Err)
		}
		return Message{}, fmt.Errorf("compaction failed: %s", reply.ErrorMessage)
	case reply.StopReason == StopLength:
		return Message{}, errors.New("compaction failed: the summary hit the output limit")
	case len(reply.ToolCalls()) > 0 || strings.TrimSpace(reply.Text()) == "":
		return Message{}, errors.New("compaction failed: the model did not write a summary")
	}
	return reply, nil
}

// conversationText writes messages out as text, so the summarizer reads the conversation instead
// of continuing it. Reasoning is left out and long tool results are cut.
func conversationText(msgs []provider.Message) string {
	var out []string
	add := func(who, text string) {
		if text != "" {
			out = append(out, "["+who+"]: "+text)
		}
	}
	for _, m := range msgs {
		who := "User"
		if m.Role == provider.RoleAssistant {
			who = "Assistant"
		}
		for _, p := range m.Content {
			switch p.Type {
			case provider.PartText:
				add(who, p.Text)
			case provider.PartToolCall:
				add("Tool call", p.ToolName+" "+string(p.ToolInput))
			case provider.PartToolResult:
				add("Tool result", cutText(p.ToolOutput, maxSummarizedResult))
			case provider.PartImage, provider.PartFile:
				add(who, "("+strings.TrimSpace(string(p.Type)+" "+p.Filename)+")")
			}
		}
	}
	return strings.Join(out, "\n\n")
}

func cutText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return fmt.Sprintf("%s\n[... %d more characters]", string(r[:n]), len(r)-n)
}
