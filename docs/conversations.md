# Conversations

How to define an agent, what happens during a run, and what you keep after it.

## Defining an agent

```go
var support = minyan.Define(model).
    System("You answer questions about orders. Be brief.").
    Tools(findOrder, refund).
    Temperature(0.2).
    MaxTurns(20)

a := support.New()         // a new conversation
a = support.New(saved...)  // a saved one
reply, err := support.Prompt(ctx, "Where is order 1042?") // a single question
```

| Method | Sets |
|---|---|
| `Model`, `System`, `Thinking` | the model, the system prompt, the reasoning level; the last call wins |
| `Tools`, `Plugin`, `BeforeToolCall`, `AfterToolCall` | adds to what is there |
| `Temperature`, `MaxOutputTokens`, `ProviderOption` | how replies are written |
| `MaxTurns`, `MaxRetries` | limits of a run |
| `PromptCaching`, `ContextWindow` | [caching](#saving-a-conversation-and-prompt-caching) and [compaction](#long-conversations) |
| `With(func(o *minyan.Options) {...})` | anything else in `Options` |

- **Values.** Every method returns a new definition and leaves the old one alone. Share them between
  goroutines, and derive variants: `support.Model(cheaper)`.
- **Plugins** get a function, which is called for every agent, because most plugins keep state for one
  conversation.
- **Temperature** is left out for models known to reject it: Claude from 4.7 on, GPT-6 and OpenAI's earlier
  reasoning models.
- **The struct.** `minyan.New(minyan.Options{...})` does the same, and the other examples in these guides use
  it. `support.Options()` gives you the struct.

## Events

`Stream` is `Prompt` as an iterator over the events of that run:

```go
for e, err := range a.Stream(ctx, "Do I need an umbrella?") {
    if err != nil {
        return err // what Prompt would return; always the last item
    }
    fmt.Print(e.TextDelta()) // the reply as it is written
}
```

Leaving the loop early aborts the run. After the loop the agent is ready for the next prompt.

`Subscribe` calls a function for the events of every run, which suits logging and long-lived UIs. The events are `agent_start/end`, `turn_start/end`,
`message_start/update/end`, `tool_execution_start/update/end` and `compaction_start/end`.

```go
a.Subscribe(func(e minyan.Event) {
    if e.Type == minyan.EventToolStart {
        fmt.Printf("[%s %s]\n", e.ToolName, e.Args)
    }
    fmt.Print(e.TextDelta()) // the reply as it is written
})
```

`TextDelta` and `ThinkingDelta` return the piece that just arrived, and `""` for every other event. Every `Message` has a `Role`
(`user`, `assistant`, `toolResult` or `custom`), so you can tell user input, model output and
tool output apart. Subscribers and the body of a `Stream` loop get one event at a time and can
call `Steer`, `FollowUp` or `Abort`. The run waits for them, so keep them fast.

For the arguments of a tool call as the model writes them, look for `message_update` events whose
`AssistantEvent.Type` is `minyan.StreamToolCallDelta`.

## Steering and follow-ups

While a run is in flight:

- `a.Steer("in Celsius, please")` adds a message after the current reply and its tool calls, before the next model call.
- `a.FollowUp("and tomorrow?")` adds a message after the run would otherwise end.
- `a.Abort()` cancels the run. The aborted turn is still recorded.

`Steer` and `FollowUp` take attachments like `Prompt` does. If the reply being written would have been
the last, the run goes on to answer them. By default the run takes one queued message at a
time; set `SteeringMode` or `FollowUpMode` to `minyan.QueueAll` to take all waiting ones at once.

A queued message joins the transcript, with a `message_end` event, when the run takes it. One that
arrives just as the run ends, or whose run is aborted, stays queued. Check after each run:

```go
_, err := a.Prompt(ctx, question)
for a.HasQueuedMessages() {
    _, err = a.Continue(ctx)
}
```

Call `a.ClearQueues()` before `a.Abort()` to drop them instead. To replace the reply rather than wait for it,
call `a.Abort()` and then `a.Steer(...)`, and let this loop answer.

A chat that takes messages at any time also needs a lock around "is a run active? steer, else start
one". [`examples/steer`](../examples/steer) shows all of this in a terminal. [`apps/chat`](../apps/chat)
keeps a queue of its own through the `GetSteeringMessages` hook, so its page can show what is waiting.

## Errors

When a model call fails or the run is aborted, `Prompt` and `Continue` return an `*minyan.RunError`:

```go
reply, err := a.Prompt(ctx, question)
var api *minyan.APIError
switch {
case errors.Is(err, context.Canceled):         // a.Abort(), or ctx was canceled
case errors.Is(err, context.DeadlineExceeded): // ctx or the connection timed out
case errors.Is(err, minyan.ErrContentFilter):  // the vendor blocked the reply
case errors.Is(err, minyan.ErrIncompleteReply): // the connection closed halfway: a.Prompt(ctx, "Go on") often helps
case errors.As(err, &api):                     // the vendor said no: api.StatusCode is 401 for a bad key, 429 for a rate limit
case err != nil:                               // anything else, such as no network
}
```

A conversation that is too long for the model is a `*minyan.ContextOverflowError`. `api.StatusCode` is 0
when the vendor reports the error in the middle of a reply. `Message.Err` has the same error in events
and `a.Messages()`; it is not part of the JSON.

`reply` then holds what had arrived. The failed turn is also in the transcript, as an assistant message with `StopReason` set to `error`
or `aborted`, and the next `Prompt` carries on from there. A tool that fails doesn't end the run:
the model gets the error, also when the tool panicked or its arguments were wrong.

These come without a `*minyan.RunError`, because no model call failed: `ErrBusy` when a run is already
active, `ErrMaxTurns` (see below), `ErrNeedsApproval` when a tool call [waits for a person](tools.md#approvals), and `ErrNothingToContinue` when `Continue` has no message to answer.

A reply that hit the output token limit is not an error: check `reply.StopReason` for
`minyan.StopLength`.

## Limiting a run

A run goes on for as long as the model calls tools. Set `MaxTurns` to cap the replies it may write
for one `Prompt`; there is no limit by default:

```go
a := minyan.New(minyan.Options{Model: model, Tools: tools, Loop: minyan.LoopConfig{MaxTurns: 20}})

reply, err := a.Prompt(ctx, question)
if errors.Is(err, minyan.ErrMaxTurns) {
    // The model wanted to go on. a.Continue(ctx) gives it 20 more turns.
}
```

The tool calls of the last reply still run, so the transcript is complete and the next `Prompt` works
too. A run whose last allowed reply is a finished answer returns no error. Queued messages stay queued.

## Partial replies

A reply that was stopped, by leaving a `Stream` loop, `a.Abort()`, a canceled `ctx` or a failed
model call, stays in `a.Messages()` as far as it got, with `StopReason` set to `aborted` or `error`.
You decide whether to save it. When the conversation goes on, the model sees only its text:
unfinished tool calls and reasoning are left out.

If the user leaving is what canceled `ctx`, save with another one, such as `context.WithoutCancel(ctx)`.

The transcript is in memory, so a crash loses the reply being written. To keep it, save a draft
now and then: `Message` on each `message_update` event is the whole reply so far.
[`examples/partial-reply`](../examples/partial-reply) does both.

## Saving a conversation and prompt caching

`a.Messages()` is the whole transcript and serializes with `encoding/json`. Assistant messages
keep what the vendor needs to replay them (thinking signatures, Claude's search results), so a
transcript you save and pass back as `Options.Messages` continues where it stopped:

```go
b, _ := json.Marshal(a.Messages())
// later
var msgs []minyan.Message
_ = json.Unmarshal(b, &msgs)
a = minyan.New(minyan.Options{Model: model, Tools: tools, Messages: msgs, Loop: loop})
```

If the process died while a tool ran, the saved transcript has a call without a result, which
vendors reject. The loop tells the model that the tool was interrupted, so the conversation goes on;
the transcript itself is not changed.

You can change the system prompt or the tools of a saved conversation. Claude 5.1 and later tie their
thinking to what came before it, so minyan asks them to leave out the thinking that no longer fits. The
messages and tool calls stay. [Reasoning](models.md#reasoning) has the details.

A conversation from another tool works the same way:

```go
Messages: []minyan.Message{
    minyan.User("Plan me a trip to Lisbon"),
    minyan.Assistant("Sure, how many days?"),
}
```

Turn on caching so each request reads the earlier conversation from the cache instead of paying
for it again:

```go
Loop: minyan.LoopConfig{StreamOptions: minyan.StreamOptions{PromptCaching: true, CacheTTL: "1h"}}
```

On Claude this marks the system prompt, the end of the request and the end of the previous one
(see `minyan.CacheBreakpoints`). The cache covers tools, then the system prompt, then messages, so
anything that changes the tools or the system prompt starts it over: a search with
`LoadInToolList`, or a system prompt with the current time in it. `Usage` on
each assistant message reports `CacheReadTokens` and `CacheWriteTokens`.

## Long conversations

Tell the loop how large the model's context window is, and it keeps conversations inside it:

```go
Loop: minyan.LoopConfig{Compaction: minyan.Compaction{ContextWindow: 200_000}}
```

When a request comes within `ReserveTokens` (16384) of the window, the model first writes a summary
of the older messages. From then on it is sent that summary and the messages since, starting with
about `KeepRecentTokens` (20000) of recent ones word for word. If the provider still rejects a
request as too long, the loop compacts and retries once. `a.Compact(ctx, "keep the prices")`
compacts on demand, also without `ContextWindow`.

The transcript loses nothing. A compaction adds one message to it, which is saved like any other:

```json
{"id":"e5","parentId":"d4","role":"custom","customType":"compaction",
 "data":{"summary":"...","firstKeptId":"c3","reason":"threshold","tokensBefore":185000}}
```

Every message has an `id` and the `parentId` of the one before it; `firstKeptId` is where the kept
part starts. Use `minyan.LinkMessages` for messages you save yourself before `AppendMessages`.

### Loading only the end

Passing the whole transcript as `Options.Messages` is always right. When conversations get long,
`minyan.LoadRecent` reads one from the newest message back and stops where the model no longer needs
more: at the `firstKeptId` of the latest compaction. The model is sent the same either way.

```go
// rows yields the saved messages: SELECT message FROM messages WHERE chat = $1 ORDER BY position DESC
rows := func(yield func(minyan.Message, error) bool) { ... }

msgs, err := minyan.LoadRecent(rows)
a := minyan.New(minyan.Options{Model: model, Messages: msgs, Loop: loop})
```

`a.Messages()` then holds only that part. So append each new message to your storage on
`message_end` instead of saving `a.Messages()` over the conversation, and read older messages, token
totals and custom messages of your own from your storage.

### Good to know

- **Cost.** A compaction is one extra model call, and the cached conversation starts over after it.
  `Compaction.Model` can be a cheaper model; its window has to fit the conversation too.
- **Failure.** Without a complete summary the conversation stays as it was, and `compaction_end`
  carries the error.
- **Deferred tools** that were already found stay available.

## `prompt`: build a system prompt from parts

```go
sys := prompt.Build(prompt.Options{
    Instructions: "You are a support assistant for Acme.",
    Tools:        tools, // lists each tool's PromptSnippet and adds its PromptGuidelines
    Guidelines:   []string{"Confirm the order id before refunding."},
    Sections:     []prompt.Section{{Name: "policy", Body: refundPolicy}},
})
```

It adds no text of its own: `prompt.Build(prompt.Options{})` returns `""`. Deferred tools are skipped.
