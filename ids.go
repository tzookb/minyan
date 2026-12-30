package minyan

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strconv"
)

func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:]) // never fails
	return hex.EncodeToString(b[:])
}

func lastID(msgs []Message) string {
	if len(msgs) == 0 {
		return ""
	}
	return msgs[len(msgs)-1].ID
}

// link places m after the message with the ID parent. An ID the app set itself is kept.
func link(m *Message, parent string) {
	if m.ID == "" {
		m.ID = newID()
	}
	m.ParentID = parent
}

// LinkMessages returns msgs with the ID and ParentID they get when they follow transcript. The
// agent links every message it adds; use this for messages you save to disk yourself before you
// pass them to AppendMessages.
func LinkMessages(transcript []Message, msgs ...Message) []Message {
	parent := lastID(transcript)
	out := slices.Clone(msgs)
	for i := range out {
		link(&out[i], parent)
		parent = out[i].ID
	}
	return out
}

// identify returns msgs with an ID on every message. A message without one is named after its
// position, so a transcript saved without IDs gets the same ones each time it is loaded. msgs is
// not modified.
func identify(msgs []Message) []Message {
	if !slices.ContainsFunc(msgs, func(m Message) bool { return m.ID == "" }) {
		return msgs
	}
	used := make(map[string]bool, len(msgs))
	for _, m := range msgs {
		used[m.ID] = true
	}
	out := slices.Clone(msgs)
	for i := range out {
		if out[i].ID != "" {
			continue
		}
		id := "m" + strconv.Itoa(i+1)
		for used[id] {
			id += "x"
		}
		used[id] = true
		out[i].ID = id
		if i > 0 {
			out[i].ParentID = out[i-1].ID
		}
	}
	return out
}
