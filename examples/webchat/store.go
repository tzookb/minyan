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

	"github.com/tzookb/minyan"
)

// A conversation is one JSONL file with one minyan.Message per line.

// modelChange is the CustomType of the message that records which model a conversation uses from
// that point on. Custom messages are part of the transcript but never sent to the model.
const modelChange = "model_change"

func modelChangeMessage(id string) minyan.Message {
	return minyan.Message{Role: minyan.RoleCustom, CustomType: modelChange, Data: id, Timestamp: time.Now().UnixMilli()}
}

// currentModel returns the last recorded model, or "" when there is none.
func currentModel(msgs []minyan.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if m := msgs[i]; m.Role == minyan.RoleCustom && m.CustomType == modelChange {
			id, _ := m.Data.(string)
			return id
		}
	}
	return ""
}

// readTranscript returns the saved messages and the size of the file up to the last complete
// line. A process killed in the middle of a write leaves half a line at the end; it is ignored.
func readTranscript(path string) (msgs []minyan.Message, size int64, err error) {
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
		var m minyan.Message
		if err := json.Unmarshal(line, &m); err != nil {
			return nil, 0, fmt.Errorf("%s line %d: %w", path, n, err)
		}
		msgs = append(msgs, m)
	}
}

func appendMessage(f *os.File, m minyan.Message) error {
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return err
}
