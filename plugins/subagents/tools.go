package subagents

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tzookb/minyan"
)

// maxWait is the longest a check_subagent call waits.
const maxWait = 300

type sendArgs struct {
	Message        string `json:"message" desc:"What the sub-agent should do or know. It doesn't see this conversation, so a first message must hold everything it needs."`
	Agent          string `json:"agent,omitempty" desc:"Which sub-agent to start. Leave it out for a follow-up."`
	ConversationID string `json:"conversation_id,omitempty" desc:"The conversation to send a follow-up to. Leave it out to start a new one."`
}

type checkArgs struct {
	ConversationID string `json:"conversation_id,omitempty" desc:"The conversation to check. Leave it out for a list of all."`
	WaitSeconds    int    `json:"wait_seconds,omitempty" desc:"Wait up to this long for the sub-agent to finish, or for any of them without a conversation_id. At most 300."`
}

type stopArgs struct {
	ConversationID string `json:"conversation_id"`
}

func (s *Subagents) sendTool() minyan.Tool {
	var b strings.Builder
	b.WriteString("Give a sub-agent work to do in the background. Returns a conversation ID at once, without waiting for the answer: " +
		"go on with other work, or start more sub-agents for independent parts. You are told when it finishes, so don't check over and over.\n\n" +
		"With conversation_id, sends a follow-up to a conversation you started. The sub-agent remembers what was said, " +
		"and if it is still working it sees the message at its next step.\n\nSub-agents:")
	for _, a := range s.opts.Agents {
		fmt.Fprintf(&b, "\n- %s: %s", a.Name, a.Description)
	}
	t := minyan.NewTool("send_to_subagent", b.String(), func(ctx context.Context, a sendArgs) (minyan.ToolResult, error) {
		c, followUp, err := s.send(ctx, a.Agent, a.ConversationID, a.Message)
		if err != nil {
			return minyan.ToolResult{}, err
		}
		text := fmt.Sprintf("Started. conversation_id: %s", c.ID)
		if followUp {
			text = fmt.Sprintf("Sent. %s is working on it.", c.ID)
		}
		return minyan.TextResult(text, c), nil
	})
	t.Parameters = withEnum(t.Parameters, "agent", s.names())
	return t
}

func (s *Subagents) checkTool() minyan.Tool {
	return minyan.NewTool("check_subagent",
		"See how a sub-agent is doing: its status, its latest tool calls while it works, and its answer. "+
			"Set wait_seconds when you can't go on without the answer.",
		func(ctx context.Context, a checkArgs) (minyan.ToolResult, error) {
			if a.ConversationID == "" {
				return s.checkAll(ctx, a.WaitSeconds), nil
			}
			return s.check(ctx, a.ConversationID, a.WaitSeconds)
		})
}

func (s *Subagents) stopTool() minyan.Tool {
	return minyan.NewTool("stop_subagent",
		"Stop a sub-agent that is stuck or no longer needed. What it did is kept, and a follow-up lets it go on. "+
			"To only change its course, send it a message instead.",
		func(_ context.Context, a stopArgs) (string, error) {
			wasRunning, err := s.stop(a.ConversationID)
			if err != nil {
				return "", err
			}
			if !wasRunning {
				return a.ConversationID + " was not running.", nil
			}
			return a.ConversationID + " is stopped.", nil
		})
}

func (s *Subagents) check(ctx context.Context, id string, wait int) (minyan.ToolResult, error) {
	s.mu.Lock()
	c, err := s.find(id)
	s.mu.Unlock()
	if err != nil {
		return minyan.ToolResult{}, err
	}
	s.waitSeconds(ctx, wait, func() bool { return c.Status != Running })
	s.mu.Lock()
	defer s.mu.Unlock()
	text := c.read()
	return minyan.TextResult(text, c.Conversation), nil
}

// checkAll lists the conversations without their answers, which could be long.
func (s *Subagents) checkAll(ctx context.Context, wait int) minyan.ToolResult {
	s.waitSeconds(ctx, wait, s.anyNews)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.convs) == 0 {
		return minyan.TextResult("No conversations yet.", nil)
	}
	var lines []string
	var all []Conversation
	for _, c := range s.convs {
		c.news = false
		line := "- " + c.summary()
		if len(c.unread) > 0 {
			line += ", has an answer you haven't read"
		}
		lines = append(lines, line)
		all = append(all, c.Conversation)
	}
	return minyan.TextResult(strings.Join(lines, "\n"), all)
}

func (s *Subagents) waitSeconds(ctx context.Context, seconds int, ready func() bool) {
	if seconds <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(min(seconds, maxWait))*time.Second)
	defer cancel()
	s.wait(ctx, ready)
}

// read is the report of one conversation. The caller holds the lock.
func (c *conversation) read() string {
	var b strings.Builder
	b.WriteString(c.summary())
	if c.Status == Running && len(c.recent) > 0 {
		b.WriteString("\nLatest tool calls:\n- " + strings.Join(c.recent, "\n- "))
	}
	answers := c.unread
	if len(answers) == 0 && c.Reply != "" && c.Status != Running {
		answers = []string{c.Reply} // asked again
	}
	switch {
	case len(answers) > 0:
		b.WriteString("\n\nAnswer:\n" + strings.Join(answers, "\n\n---\n\n"))
	case c.Status == Done:
		b.WriteString("\n\nIt ended without an answer.")
	}
	c.unread, c.news = nil, false
	return b.String()
}

// summary is one line about the conversation.
func (c *conversation) summary() string {
	status, end := string(c.Status), c.EndedAt
	if c.Status == Running {
		end = time.Now()
		if c.stopping {
			status = "stopping"
		}
	}
	out := fmt.Sprintf("%s (%s): %s, %s, %d tool calls", c.ID, c.Agent, status, end.Sub(c.StartedAt).Round(time.Second), c.ToolCalls)
	if c.Error != "" {
		out += ", error: " + c.Error
	}
	return out
}

// withEnum lists the allowed values of a property, which a struct tag can't do for values known only
// at run time.
func withEnum(schema json.RawMessage, property string, values []string) json.RawMessage {
	var s map[string]any
	if err := json.Unmarshal(schema, &s); err != nil {
		panic(err) // the schema is our own
	}
	s["properties"].(map[string]any)[property].(map[string]any)["enum"] = slices.Clone(values)
	out, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return out
}
