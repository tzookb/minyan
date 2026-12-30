package minyan

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/zendev-sh/goai/provider"
)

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
