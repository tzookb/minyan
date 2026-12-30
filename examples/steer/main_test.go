package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/tzookb/minyan"
	"github.com/zendev-sh/goai/provider/anthropic"
)

// echo answers "re: <the last message>". When that is "wait", it first reports on started and then
// blocks until finish is closed or the run is aborted.
func echo(started chan<- struct{}, finish <-chan struct{}) minyan.StreamFn {
	return func(ctx context.Context, _ minyan.Model, req minyan.StreamRequest, _ func(minyan.StreamEvent)) minyan.Message {
		text := req.Messages[len(req.Messages)-1].Content[0].Text
		if text == "wait" {
			started <- struct{}{}
			select {
			case <-finish:
			case <-ctx.Done():
				m := minyan.Assistant("par")
				m.StopReason = minyan.StopAborted
				return m
			}
		}
		return minyan.Assistant("re: " + text)
	}
}

func newChat(model minyan.StreamFn) *chat {
	return &chat{done: func(error) {}, agent: minyan.New(minyan.Options{Model: anthropic.Chat("test"), Loop: minyan.LoopConfig{Stream: model}})}
}

func TestMessagesDuringAReply(t *testing.T) {
	for _, tt := range []struct {
		name string
		do   func(c *chat)
		want string
	}{
		{"say goes before later", func(c *chat) { c.later("B"); c.say("A") }, "wait, re: wait, A, re: A, B, re: B"},
		{"now replaces the reply", func(c *chat) { c.now("A") }, "wait, par, A, re: A"},
		{"stop drops the queue", func(c *chat) { c.say("A"); c.later("B"); c.stop() }, "wait, par"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			started, finish := make(chan struct{}), make(chan struct{})
			c := newChat(echo(started, finish))
			c.say("wait")
			<-started
			tt.do(c)
			close(finish)
			c.runs.Wait()
			var got []string
			for _, m := range c.agent.Messages() {
				got = append(got, m.Text())
			}
			if s := strings.Join(got, ", "); s != tt.want {
				t.Fatalf("got  %s\nwant %s", s, tt.want)
			}
		})
	}
}

// Messages keep arriving while runs end: each one must reach the model, in this run or
// the next. A message that comes as a run starts can share a reply with the one that started it.
func TestNoMessageIsStranded(t *testing.T) {
	c := newChat(echo(nil, nil))
	const n = 200
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { c.say(fmt.Sprint(i)) })
	}
	wg.Wait()
	c.runs.Wait()
	msgs := c.agent.Messages()
	sent := map[string]bool{}
	for _, m := range msgs {
		if m.Role == minyan.RoleUser {
			sent[m.Text()] = true
		}
	}
	if len(sent) != n || msgs[len(msgs)-1].Role != minyan.RoleAssistant || c.agent.HasQueuedMessages() {
		t.Fatalf("%d of %d sent, last is from %s, queued: %v", len(sent), n, msgs[len(msgs)-1].Role, c.agent.HasQueuedMessages())
	}
}
