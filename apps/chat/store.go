package chat

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tzookb/minyan"
)

// Store keeps conversations. A message never changes once it is added, so a store that syncs only has
// to copy new ones. Its methods can be called from several goroutines.
type Store interface {
	// List returns the conversations with a user message, most recently used first.
	List() ([]Summary, error)
	// Create starts a conversation. It fails when the id is taken.
	Create(id string, first minyan.Message) error
	// Load returns the whole transcript, or ErrNotFound.
	Load(id string) ([]minyan.Message, error)
	Append(id string, m minyan.Message) error
	Delete(id string) error
}

// ErrNotFound is what a Store returns for a conversation it doesn't have.
var ErrNotFound = errNotFound

// Summary is one row of the conversation list.
type Summary struct {
	ID      string `json:"id"`
	Title   string `json:"title"`   // see Title
	Updated int64  `json:"updated"` // Timestamp of the last message
}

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

// Files is a Store in a folder: a JSONL file per conversation, with one minyan.Message per line.
type Files string

func (dir Files) path(id string) string { return filepath.Join(string(dir), id+".jsonl") }

func (dir Files) Create(id string, first minyan.Message) error {
	f, err := os.OpenFile(dir.path(id), os.O_CREATE|os.O_EXCL|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(appendMessage(f, first), f.Close())
}

func (dir Files) Load(id string) ([]minyan.Message, error) {
	msgs, size, err := readTranscript(dir.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	// Drop half a line, or the next message would be added to it.
	return msgs, os.Truncate(dir.path(id), size)
}

func (dir Files) Append(id string, m minyan.Message) error {
	f, err := os.OpenFile(dir.path(id), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(appendMessage(f, m), f.Close())
}

func (dir Files) Delete(id string) error { return os.Remove(dir.path(id)) }

func (dir Files) List() ([]Summary, error) {
	files, err := filepath.Glob(filepath.Join(string(dir), "*.jsonl"))
	if err != nil {
		return nil, err
	}
	out := []Summary{}
	for _, f := range files {
		row := Summary{ID: strings.TrimSuffix(filepath.Base(f), ".jsonl")}
		msgs, _, err := readTranscript(f)
		if err != nil {
			row.Title = fmt.Sprintf("Unreadable: %s", filepath.Base(f))
		}
		for _, m := range msgs {
			row.Updated = m.Timestamp
			if row.Title == "" && m.Role == minyan.RoleUser {
				row.Title = Title(m)
			}
		}
		if row.Title != "" { // empty when nothing was ever sent
			out = append(out, row)
		}
	}
	slices.SortFunc(out, func(a, b Summary) int { return cmp.Compare(b.Updated, a.Updated) })
	return out, nil
}
