// Package subagents lets an agent hand work to other agents, which run in the background while it
// goes on.
//
//	subs := subagents.New(subagents.Options{Agents: []subagents.Agent{{
//		Name:        "researcher",
//		Description: "Searches the web and reports what it found, with sources.",
//		New: func(conversationID string) *minyan.Agent {
//			return minyan.New(minyan.Options{Model: model, Tools: webTools})
//		},
//	}}})
//	defer subs.Close()
//	a := minyan.New(minyan.Options{Model: model, Plugins: []minyan.Plugin{subs.Plugin()}})
//
// The main agent gets three tools, which stay the same for the whole conversation:
//
//   - send_to_subagent starts a conversation and returns its ID at once. With the ID of an earlier
//     conversation it sends a follow-up, also while the sub-agent is still working.
//   - check_subagent reports how a conversation is going, and what the sub-agent answered.
//   - stop_subagent ends the work in progress.
//
// The main agent is told when a sub-agent finishes: at its next step, or with the next prompt if its
// own run is over by then. To react sooner, see Options.OnDone and Options.WaitForAll.
package subagents

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tzookb/minyan"
)

// Agent is a kind of sub-agent that the main agent can start.
type Agent struct {
	// Name is what the main agent calls it, for example "researcher".
	Name string
	// Description tells the main agent what it is good at and what it needs to know.
	Description string
	// New creates the agent of a new conversation. It must return a new one every time: the agent
	// keeps the transcript. Subscribe to it here to show or log what it does. It can be called from
	// several goroutines at once.
	New func(conversationID string) *minyan.Agent
}

// Options configure New. Only Agents is required.
type Options struct {
	Agents []Agent
	// MaxRunning is how many sub-agents may work at the same time; 0 is no limit. Past it,
	// send_to_subagent fails and the main agent can wait or stop one. To limit how long each one
	// works, set LoopConfig.MaxTurns on the agent that Agent.New returns.
	MaxRunning int
	// WaitForAll keeps a run of the main agent going until its sub-agents are done, so that Prompt
	// returns an answer that has their work in it. Without it Prompt returns when the main agent has
	// nothing more to do, and the sub-agents go on. While a run waits, it doesn't take messages
	// queued with Steer or FollowUp.
	WaitForAll bool
	// OnDone is called each time a sub-agent stops working, whatever the reason. An app that wants
	// the main agent to react right away can prompt it then with Notices. It runs on the
	// sub-agents' goroutines: guard what it shares, and don't call Close in it.
	OnDone func(Conversation)
}

// Status says what a conversation is doing.
type Status string

const (
	Running Status = "running"
	Done    Status = "done"    // the sub-agent answered, and waits for a follow-up
	Failed  Status = "failed"  // see Conversation.Error; a follow-up tries again
	Stopped Status = "stopped" // by stop_subagent or Subagents.Stop; a follow-up goes on
)

// Conversation is a snapshot of a conversation with a sub-agent. The tools put it in
// ToolResult.Details, for a UI.
type Conversation struct {
	ID     string `json:"id"`
	Agent  string `json:"agent"`
	Status Status `json:"status"`
	// Error is why it failed.
	Error string `json:"error,omitempty"`
	// Reply is the last thing the sub-agent answered.
	Reply string `json:"reply,omitempty"`
	// ToolCalls counts the tool calls since the work began.
	ToolCalls int `json:"toolCalls"`
	// StartedAt and EndedAt are those of the latest piece of work. EndedAt is zero while it runs.
	StartedAt time.Time `json:"startedAt"`
	EndedAt   time.Time `json:"endedAt,omitzero"`
}

// Subagents holds the conversations of one main agent. Create one with New for every main agent, and
// call Close when that conversation is over.
type Subagents struct {
	opts Options

	mu      sync.Mutex
	closed  bool
	convs   []*conversation // in the order they were started
	changed chan struct{}   // closed and replaced each time a sub-agent stops working
	work    sync.WaitGroup
}

// conversation is guarded by Subagents.mu, which is never held while the agent runs.
type conversation struct {
	Conversation
	agent    *minyan.Agent
	ctx      context.Context
	cancel   context.CancelFunc
	stopping bool     // Stop was called on the work in progress
	news     bool     // it finished, and the main agent has not been told
	unread   []string // replies the main agent has not read
	recent   []string // the latest tool calls
}

// New creates the sub-agents of one main agent. It panics when an Agent has no name or no New
// function, or when two have the same name, so a mistake shows up at startup.
func New(o Options) *Subagents {
	o.Agents = slices.Clone(o.Agents)
	if len(o.Agents) == 0 {
		panic("subagents: Options.Agents is empty")
	}
	for i, a := range o.Agents {
		if a.Name == "" || a.New == nil {
			panic(fmt.Sprintf("subagents: agent %d needs a Name and a New function", i))
		}
		if slices.ContainsFunc(o.Agents[:i], func(b Agent) bool { return b.Name == a.Name }) {
			panic(fmt.Sprintf("subagents: there are two agents named %q", a.Name))
		}
	}
	return &Subagents{opts: o, changed: make(chan struct{})}
}

// Plugin returns the plugin for the main agent.
func (s *Subagents) Plugin() minyan.Plugin {
	p := minyan.Plugin{
		Name:                "subagents",
		Tools:               []minyan.Tool{s.sendTool(), s.checkTool(), s.stopTool()},
		GetSteeringMessages: []minyan.GetMessagesHook{s.Notices},
	}
	if s.opts.WaitForAll {
		p.FinishTurn = []minyan.FinishTurnHook{s.waitForAll}
	}
	return p
}

// Conversations returns all conversations, the oldest first.
func (s *Subagents) Conversations() []Conversation {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Conversation, len(s.convs))
	for i, c := range s.convs {
		out[i] = c.Conversation
	}
	return out
}

// Notices takes the messages that tell the main agent which sub-agents finished since it last heard
// of them. A run takes them by itself. Use it to start one when the main agent is idle:
//
//	if msgs := subs.Notices(); len(msgs) > 0 {
//		a.Send(ctx, msgs...)
//	}
//
// The messages name the conversations but don't quote the sub-agents: what those write can come from
// a web page or a file, and should reach the model as a tool result, not as words of the user.
func (s *Subagents) Notices() []minyan.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	var lines []string
	for _, c := range s.convs {
		if c.news {
			c.news = false
			lines = append(lines, fmt.Sprintf("- %s (%s): %s", c.ID, c.Agent, c.Status))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return []minyan.Message{minyan.User("[Automatic notice, not written by the user] These sub-agents finished. Read their answers with check_subagent:\n" +
		strings.Join(lines, "\n"))}
}

// Stop aborts the work of a sub-agent. It returns at once; OnDone follows when the work has ended.
// It fails when there is no such conversation, and does nothing when it isn't running.
func (s *Subagents) Stop(conversationID string) error {
	_, err := s.stop(conversationID)
	return err
}

func (s *Subagents) stop(id string) (wasRunning bool, _ error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.find(id)
	if err != nil {
		return false, err
	}
	wasRunning = c.Status == Running
	c.stop()
	return wasRunning, nil
}

// Close stops all sub-agents and waits until they have ended. No new work can start after it.
func (s *Subagents) Close() {
	s.mu.Lock()
	s.closed = true
	for _, c := range s.convs {
		c.stop()
	}
	s.mu.Unlock()
	s.work.Wait()
}

// send starts a conversation with the agent of that name, or sends a follow-up when id is set.
func (s *Subagents) send(ctx context.Context, name, id, text string) (_ Conversation, followUp bool, _ error) {
	if strings.TrimSpace(text) == "" {
		return Conversation{}, false, errors.New("message is empty")
	}
	if id != "" {
		c, err := s.sendFollowUp(ctx, name, id, text)
		return c, true, err
	}
	kind, err := s.kind(name)
	if err != nil {
		return Conversation{}, false, err
	}
	// Agent.New is the app's code, so call it without the lock.
	id = kind.Name + "-" + strings.ToLower(rand.Text()[:8])
	agent := kind.New(id)
	if agent == nil {
		return Conversation{}, false, fmt.Errorf("sub-agent %q could not be created", kind.Name)
	}
	c := &conversation{Conversation: Conversation{ID: id, Agent: kind.Name}, agent: agent}

	s.mu.Lock()
	defer s.mu.Unlock()
	agent.Subscribe(func(e minyan.Event) { s.watch(c, e) })
	if err := s.start(ctx, c, text); err != nil {
		return Conversation{}, false, err
	}
	s.convs = append(s.convs, c)
	return c.Conversation, false, nil
}

func (s *Subagents) sendFollowUp(ctx context.Context, name, id, text string) (Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.find(id)
	if err != nil {
		return Conversation{}, err
	}
	if name != "" && name != c.Agent {
		return Conversation{}, fmt.Errorf("conversation %s is with %q, not %q", id, c.Agent, name)
	}
	if c.Status != Running {
		if err := s.start(ctx, c, text); err != nil {
			return Conversation{}, err
		}
		return c.Conversation, nil
	}
	if s.closed {
		return Conversation{}, errClosed
	}
	if c.stopping {
		// The aborted run leaves the queue alone, and run goes on with it.
		c.stopping = false
		c.ctx, c.cancel = background(ctx)
	}
	c.agent.Steer(text)
	return c.Conversation, nil
}

var errClosed = errors.New("the app is shutting down: sub-agents can't start")

// start puts an idle sub-agent to work. The caller holds the lock.
func (s *Subagents) start(ctx context.Context, c *conversation, text string) error {
	if s.closed {
		return errClosed
	}
	if n := s.running(); s.opts.MaxRunning > 0 && n >= s.opts.MaxRunning {
		return fmt.Errorf("%d sub-agents are running, which is the limit: wait for one with check_subagent, or stop one", n)
	}
	c.Status, c.Error, c.ToolCalls, c.recent = Running, "", 0, nil
	c.StartedAt, c.EndedAt = time.Now(), time.Time{}
	c.stopping, c.news = false, false
	c.ctx, c.cancel = background(ctx)
	first := c.ctx
	s.work.Go(func() { s.run(first, c, text) })
	return nil
}

// background is a ctx for work that outlives the tool call: it has the values of ctx, such as the
// user and the trace span, but not its end.
func background(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithCancel(context.WithoutCancel(ctx))
}

// run answers text, then the follow-ups that came too late for that run.
func (s *Subagents) run(ctx context.Context, c *conversation, text string) {
	next := func(ctx context.Context) (minyan.Message, error) {
		reply, err := c.agent.Prompt(ctx, text)
		return denyAll(ctx, c.agent, reply, err)
	}
	for {
		before := len(c.agent.Messages())
		reply, err := safely(ctx, next)
		progress := len(c.agent.Messages()) > before
		var ended *Conversation
		if ctx, ended = s.finish(c, reply, err, progress); ended != nil {
			if s.opts.OnDone != nil {
				s.opts.OnDone(*ended)
			}
			return
		}
		next = func(ctx context.Context) (minyan.Message, error) {
			reply, err := c.agent.Continue(ctx)
			return denyAll(ctx, c.agent, reply, err)
		}
	}
}

// denyAll goes on with a run that stopped for approvals by denying them: nobody is there to ask, and the
// conversation would be stuck.
func denyAll(ctx context.Context, a *minyan.Agent, reply minyan.Message, err error) (minyan.Message, error) {
	for errors.Is(err, minyan.ErrNeedsApproval) && ctx.Err() == nil {
		var decisions []minyan.Decision
		for _, call := range a.PendingApprovals() {
			decisions = append(decisions, minyan.Deny(call.ID, "a sub-agent can't ask for approval"))
		}
		reply, err = a.Resume(ctx, decisions...)
	}
	return reply, err
}

// safely turns a panic of a hook or model into an error: here it would take down the whole app.
func safely(ctx context.Context, run func(context.Context) (minyan.Message, error)) (_ minyan.Message, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("the sub-agent panicked: %v", r)
		}
	}()
	return run(ctx)
}

// finish records how a run ended. It returns the conversation when the work is over, or the ctx for
// another run when messages are waiting.
func (s *Subagents) finish(c *conversation, reply minyan.Message, err error, progress bool) (context.Context, *Conversation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var failed *minyan.RunError
	if errors.As(err, &failed) {
		c.answered(reply) // what had arrived; finished replies come through watch
	}
	if c.agent.HasQueuedMessages() {
		if progress {
			return c.ctx, nil
		}
		c.agent.ClearQueues() // the agent can't run at all, so trying again would never end
	}
	c.cancel()
	c.EndedAt = time.Now()
	switch {
	case c.stopping:
		c.Status = Stopped
	case err != nil:
		c.Status, c.Error, c.news = Failed, err.Error(), true
	default:
		c.Status, c.news = Done, true
	}
	close(s.changed)
	s.changed = make(chan struct{})
	ended := c.Conversation
	return nil, &ended
}

// watch follows the events of a sub-agent.
func (s *Subagents) watch(c *conversation, e minyan.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch e.Type {
	case minyan.EventToolStart:
		c.ToolCalls++
		c.recent = append(c.recent, e.ToolName+" "+shorten(string(e.Args), 200))
		if len(c.recent) > 5 {
			c.recent = c.recent[1:]
		}
	case minyan.EventMessageEnd:
		// A follow-up can come while an answer is written. Then the run goes on and Prompt returns
		// only the last answer, so collect them here.
		m := e.Message
		if m.Role == minyan.RoleAssistant && m.StopReason != minyan.StopError && m.StopReason != minyan.StopAborted && len(m.ToolCalls()) == 0 {
			c.answered(*m)
		}
	}
}

func (c *conversation) answered(m minyan.Message) {
	if text := strings.TrimSpace(m.Text()); text != "" {
		c.Reply = text
		c.unread = append(c.unread, text)
	}
}

// stop aborts the work in progress, if any. The caller holds the lock.
func (c *conversation) stop() {
	if c.Status != Running {
		return
	}
	c.stopping = true
	c.cancel()
	c.agent.ClearQueues()
}

func (s *Subagents) running() int {
	n := 0
	for _, c := range s.convs {
		if c.Status == Running {
			n++
		}
	}
	return n
}

func (s *Subagents) find(id string) (*conversation, error) {
	for _, c := range s.convs {
		if c.ID == id {
			return c, nil
		}
	}
	return nil, fmt.Errorf("there is no conversation %q: it may be from before the app restarted. Start a new one with send_to_subagent", id)
}

func (s *Subagents) kind(name string) (Agent, error) {
	if name == "" && len(s.opts.Agents) == 1 {
		return s.opts.Agents[0], nil
	}
	for _, a := range s.opts.Agents {
		if a.Name == name {
			return a, nil
		}
	}
	return Agent{}, fmt.Errorf("agent must be one of: %s", strings.Join(s.names(), ", "))
}

func (s *Subagents) names() []string {
	var out []string
	for _, a := range s.opts.Agents {
		out = append(out, a.Name)
	}
	return out
}

// wait blocks until ready, which is called with the lock held, or until ctx ends.
func (s *Subagents) wait(ctx context.Context, ready func() bool) {
	for {
		s.mu.Lock()
		ok, changed := ready(), s.changed
		s.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return
		}
	}
}

// anyNews reports whether there is something to tell the main agent, or nothing left to wait for.
func (s *Subagents) anyNews() bool {
	return s.running() == 0 || slices.ContainsFunc(s.convs, func(c *conversation) bool { return c.news })
}

// waitForAll holds the run when the main agent would end it with sub-agents still at work. Going on
// makes the loop take the Notices.
func (s *Subagents) waitForAll(ctx context.Context, t minyan.TurnContext) minyan.TurnDecision {
	failed := t.Message.StopReason == minyan.StopError || t.Message.StopReason == minyan.StopAborted
	if failed || len(t.ToolResults) > 0 || t.Decision == minyan.TurnEnd {
		return minyan.TurnDefault
	}
	s.wait(ctx, s.anyNews)
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() == nil && !slices.ContainsFunc(s.convs, func(c *conversation) bool { return c.news }) {
		return minyan.TurnDefault
	}
	return minyan.TurnContinue // for an aborted run too: its next turn records that it was aborted
}

// shorten cuts s to about n bytes, between characters.
func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}
