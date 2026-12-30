package minyan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"testing"
)

// backward yields msgs from the last to the first and counts how many were read.
func backward(msgs []Message, read *int) iter.Seq2[Message, error] {
	return func(yield func(Message, error) bool) {
		for _, m := range slices.Backward(msgs) {
			*read++
			if !yield(m, nil) {
				return
			}
		}
	}
}

// The model must be sent the same whether all or only the recent messages were loaded, also after
// the next compaction, which builds on the summary.
func TestLoadRecentSendsTheSame(t *testing.T) {
	long := strings.Repeat("word ", 300)
	var sent []string
	loop := LoopConfig{Compaction: Compaction{ContextWindow: 3000},
		Stream: func(_ context.Context, _ Model, req StreamRequest, _ func(StreamEvent)) Message {
			b, _ := json.Marshal(req.Messages)
			sent = append(sent, string(b))
			if req.SystemPrompt == summarySystemPrompt {
				return Assistant(fmt.Sprintf("summary, %d bytes read", len(b)))
			}
			return Assistant("ok " + long)
		}}
	talk := func(a *Agent, n int) {
		for i := range n {
			if _, err := a.Prompt(context.Background(), fmt.Sprint(i, long)); err != nil {
				t.Fatal(err)
			}
		}
	}
	first := New(Options{Model: fakeModel{}, Loop: loop})
	talk(first, 9)
	b, _ := json.Marshal(first.Messages())
	var saved []Message
	if err := json.Unmarshal(b, &saved); err != nil {
		t.Fatal(err)
	}

	read := 0
	recent, err := LoadRecent(backward(saved, &read))
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) >= len(saved)/2 || read != len(recent) {
		t.Fatalf("read %d and returned %d of %d messages", read, len(recent), len(saved))
	}

	requests := func(history []Message) []string {
		sent = nil
		talk(New(Options{Model: fakeModel{}, Loop: loop, Messages: history}), 4)
		return sent
	}
	all, some := requests(saved), requests(recent)
	if !slices.Equal(all, some) {
		t.Fatalf("all messages:\n%s\nrecent ones:\n%s", strings.Join(all, "\n"), strings.Join(some, "\n"))
	}
	if !strings.Contains(strings.Join(all, ""), "previous-summary") {
		t.Fatal("the test did not get to another compaction")
	}
}

func TestLoadRecentReadsAll(t *testing.T) {
	compaction := func(data CompactionData) Message {
		return Message{ID: "c", Role: RoleCustom, CustomType: CompactionType, Data: data}
	}
	for name, tail := range map[string][]Message{
		"never compacted":       {User("b")},
		"first kept is gone":    {compaction(CompactionData{Summary: "s", FirstKeptID: "gone"})},
		"compaction is no good": {compaction(CompactionData{FirstKeptID: "a2"})},
	} {
		saved := append([]Message{{ID: "a1", Role: RoleUser}, {ID: "a2", Role: RoleUser}}, tail...)
		read := 0
		got, err := LoadRecent(backward(saved, &read))
		if err != nil || len(got) != len(saved) || got[0].ID != "a1" {
			t.Errorf("%s: got %+v, %v", name, got, err)
		}
	}
	broken := errors.New("connection lost")
	got, err := LoadRecent(func(yield func(Message, error) bool) {
		_ = yield(User("hi"), nil) && yield(Message{}, broken)
	})
	if !errors.Is(err, broken) || got != nil {
		t.Errorf("got %+v, %v", got, err)
	}
}
