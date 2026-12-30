package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tzookb/pi-go/agent"
)

// A conversation is one JSONL file with one agent.Message per line.

// modelChange is the CustomType of the message that records which model a conversation uses from
// that point on. Custom messages are part of the transcript but never sent to the model.
const modelChange = "model_change"

func modelChangeMessage(id string) agent.Message {
	return agent.Message{Role: agent.RoleCustom, CustomType: modelChange, Data: id, Timestamp: time.Now().UnixMilli()}
}

// currentModel returns the last recorded model, or "" when there is none.
func currentModel(msgs []agent.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if m := msgs[i]; m.Role == agent.RoleCustom && m.CustomType == modelChange {
			id, _ := m.Data.(string)
			return id
		}
	}
	return ""
}

// readTranscript returns the saved messages and the size of the file up to the last complete
// line. A process killed in the middle of a write leaves half a line at the end; it is ignored.
func readTranscript(path string) (msgs []agent.Message, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return msgs, size, nil
		}
		if err != nil {
			return nil, 0, err
		}
		size += int64(len(line))
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var m agent.Message
		if err := json.Unmarshal(line, &m); err != nil {
			return nil, 0, fmt.Errorf("%s line %d: %w", path, n, err)
		}
		msgs = append(msgs, m)
	}
}

func appendMessage(f *os.File, m agent.Message) error {
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

// missingResults returns a failed result for every tool call of the last assistant message that
// has none, which happens when the process dies while a tool runs. Providers reject a transcript
// with unanswered calls, so without these the conversation could never continue.
func missingResults(msgs []agent.Message) []agent.Message {
	answered := map[string]bool{}
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		switch m.Role {
		case agent.RoleToolResult:
			answered[m.ToolCallID] = true
		case agent.RoleAssistant:
			if m.StopReason == agent.StopError || m.StopReason == agent.StopAborted {
				return nil // the calls of a failed turn are not sent again
			}
			var out []agent.Message
			for _, tc := range m.ToolCalls() {
				if !answered[tc.ID] {
					out = append(out, agent.Message{
						Role: agent.RoleToolResult, ToolCallID: tc.ID, ToolName: tc.Name, IsError: true,
						Content:   agent.Parts{agent.Text("The app stopped before this tool finished.")},
						Timestamp: time.Now().UnixMilli(),
					})
				}
			}
			return out
		}
	}
	return nil
}
