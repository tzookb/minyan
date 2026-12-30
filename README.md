# Agent framework for Go

A small framework for teams building AI apps in Go. It gives you an agent loop with tools, hooks,
events and message queues, and no opinions about what your agent is for.

**Nothing is on by default.** A plain agent has no system prompt and no tools. Everything you
send to the model is something you added.

The LLM layer is [goai](https://github.com/zendev-sh/goai), so any goai provider works
(Anthropic, OpenAI, Google, Bedrock, Ollama, OpenRouter, and others).

```sh
go get github.com/tzookb/pi-go
```

## The smallest agent

```go
a := agent.New(agent.Options{
    Model: anthropic.Chat("claude-opus-5-5"), // reads ANTHROPIC_API_KEY
})

if err := a.Prompt(ctx, agent.UserText("Say hello in five words.")); err != nil {
    log.Fatal(err)
}
msgs := a.Messages()
fmt.Println(msgs[len(msgs)-1].Text())
```

That request carries one user message: no system prompt and no tool definitions.
See [`examples/plain`](examples/plain).

## Adding things

Each capability is a field you set or a function you call.

| You want | Add |
|---|---|
| A system prompt | `agent.Options{SystemPrompt: "..."}`, or `a.SetSystemPrompt(...)` later |
| Tools | `agent.Options{Tools: []agent.Tool{...}}`, or `a.SetTools(...)` |
| Earlier conversation | `agent.Options{Messages: ...}`, or `a.AppendMessages(...)` |
| Reasoning | `agent.Options{ThinkingLevel: agent.ThinkingHigh}` |
| Hooks | `agent.Options{Loop: agent.LoopConfig{...}}` (see below) |
| Live output | `a.Subscribe(func(e agent.Event) {...})` |

### Tools

A tool is a struct: a name, a description, a JSON Schema and a function.

```go
weather := agent.Tool{
    Name:        "get_weather",
    Description: "Current weather for a city",
    Parameters:  json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}},"required":["city"],"additionalProperties":false}`),
    Execute: func(ctx context.Context, id string, args json.RawMessage, _ func(agent.ToolResult)) (agent.ToolResult, error) {
        var in struct{ City string `json:"city"` }
        _ = json.Unmarshal(args, &in) // already validated against Parameters
        return agent.TextResult("Sunny, 22°C in "+in.City, nil), nil
    },
}
```

- **Validation.** Arguments are checked against `Parameters` before `Execute` runs. A call that
  fails validation never reaches `Execute`; the model gets the error back and can retry.
- **Results.** `Content` goes to the model. `Details` is for your logs and UI and is never sent.
  Set `IsError` to report a failure. If every result in a batch sets `Terminate`, the run stops.
- **Execution.** Tool calls in one turn run in parallel by default. Set
  `ExecutionMode: agent.Sequential` on a tool to run the batch one call at a time.

Examples: [`tool-args`](examples/tool-args) (arguments and validation),
[`tool-deps`](examples/tool-deps) (injecting dependencies like a DB or API client),
[`tool-context`](examples/tool-context) (cancellation, progress updates).

### Deferred tools

With many tools, their definitions fill the context and the model picks worse. Set
`Deferred: true` on the ones it rarely needs, and keep the few it uses all the time loaded:

```go
Tools: []agent.Tool{
    readFile,                                    // always loaded
    {Name: "create_invoice", Deferred: true, ...}, // loaded when the model searches for it
}
```

This works on every vendor. There are three ways a found tool becomes callable, and they differ
in what they do to the prompt cache:

| | Who searches | How the model calls the tool | Prompt cache after a search |
|---|---|---|---|
| `LoadInResult` (default) | the loop's `tool_search` | through `call_tool` | kept |
| `LoadInToolList` | the loop's `tool_search` | directly | rebuilt once, from the tool list on |
| `NativeToolSearch` | the vendor | directly, in the same response | kept |

- **`LoadInResult`.** The loop adds two fixed tools. `tool_search` lists the names of the deferred
  tools and returns the definitions of the ones it finds. `call_tool` takes a name and arguments
  and runs that tool. The tool list never changes, so nothing is lost from the cache. The loop
  unwraps `call_tool`: arguments are validated against the real tool's schema, and your hooks,
  events and tool results see the real tool's name and arguments.
- **`LoadInToolList`.** Found tools are added to the tool list of the next request
  (`Loop: agent.LoopConfig{DeferredLoading: agent.LoadInToolList}`). The model calls them like any
  other tool, which some models do more reliably for tools with large schemas, but every search
  that finds new tools costs one full cache miss.
- **Claude's own search.** Claude searches and calls the tool in one response, with no extra
  model call, and keeps the cache. goai doesn't say which vendor a model belongs to, so you turn
  it on:

  ```go
  Loop: agent.LoopConfig{
      NativeToolSearch: func(m provider.LanguageModel) *provider.ToolDefinition {
          d := anthropic.Tools.ToolSearchToolBM25()
          return &d // return nil for models without native search
      },
  }
  ```

  OpenAI and Gemini have native search too, but goai v0.11.0 can't carry it, so use the default there.
- **Your own search.** `LoopConfig.SearchTools` replaces the built-in keyword ranking, for example
  with embeddings.
- **What stays loaded.** With `LoadInToolList`, the loaded tools are worked out from the messages
  sent to the model, so a saved transcript resumes with the same tools, and pruning a search and
  the calls after it unloads them. Don't replace `Details` of a `tool_search` result in an
  `AfterToolCall` hook. With `LoadInResult` there is nothing to track: the definitions are in the
  search results.
- **Hooks.** `tool_search` calls go through your tool hooks like any other call. If you allow-list
  tools in `BeforeToolCall`, include it. Claude's own search runs on their side and does not.
- **Reserved names.** With deferred tools and the loop's own search, your tools can't be named
  `tool_search`, or `call_tool` with `LoadInResult`.

See [`examples/deferred-tools`](examples/deferred-tools).

### Hooks

`agent.LoopConfig` holds lists of hooks. Each list runs in order.

| Hook | Runs | Can |
|---|---|---|
| `BeforeToolCall` | before each tool call | block the call (first block wins) or rewrite its arguments |
| `AfterToolCall` | after each tool call | override fields of the result |
| `TransformContext` | before each model call | prune or inject messages; each hook gets the previous one's output |
| `ConvertToLLM` | before each model call | control exactly which messages are sent (single function) |
| `FinishTurn` | after each turn | continue or end the run (end wins) |
| `PrepareNextTurn` | before the next turn | swap model, context or thinking level |
| `GetSteeringMessages`, `GetFollowUpMessages` | between turns | feed in messages from your own sources |

```go
agent.New(agent.Options{
    Model: model,
    Tools: tools,
    Loop: agent.LoopConfig{
        BeforeToolCall: []agent.BeforeToolCallHook{
            func(ctx context.Context, c agent.ToolCallContext) *agent.BeforeToolCallResult {
                if c.ToolCall.Name == "delete_account" {
                    return &agent.BeforeToolCallResult{Block: true, Reason: "needs approval"}
                }
                return nil
            },
        },
    },
})
```

See [`examples/agent-hooks`](examples/agent-hooks).

### Events

`Subscribe` receives every event of a run: `agent_start/end`, `turn_start/end`,
`message_start/update/end`, `tool_execution_start/update/end` and `compaction_start/end`. `message_update` carries
streaming deltas (`text_delta`, `thinking_delta`, `toolcall_*`). Every `Message` has a `Role`
(`user`, `assistant`, `toolResult` or `custom`), so you can tell user input, model output and
tool output apart. Subscribers run on the loop goroutine without the agent's lock held, so they
can call `Steer`, `FollowUp` or `Abort`.

### Steering and follow-ups

While a run is in flight:

- `a.Steer(msg)` adds a message after the current tool calls finish, before the next model call.
- `a.FollowUp(msg)` adds a message after the run would otherwise end.
- `a.Abort()` cancels the run. The aborted turn is still recorded.

Errors never escape out of band: a failed or aborted model call comes back as an assistant
message with `StopReason` set to `error` or `aborted`, and `a.LastError()` returns the message.

### Saving a conversation and prompt caching

`a.Messages()` is the whole transcript and serializes with `encoding/json`. Assistant messages
keep what the vendor needs to replay them (thinking signatures, Claude's search results), so a
transcript you save and pass back as `Options.Messages` continues where it stopped:

```go
b, _ := json.Marshal(a.Messages())
// later
var msgs []agent.Message
_ = json.Unmarshal(b, &msgs)
a = agent.New(agent.Options{Model: model, Tools: tools, Messages: msgs, Loop: loop})
```

A conversation from another tool works the same way:

```go
Messages: []agent.Message{
    agent.UserText("Plan me a trip to Lisbon"),
    agent.AssistantText("Sure, how many days?"),
}
```

Turn on caching so each request reads the earlier conversation from the cache instead of paying
for it again:

```go
Loop: agent.LoopConfig{StreamOptions: agent.StreamOptions{PromptCaching: true, CacheTTL: "1h"}}
```

On Claude this marks the system prompt, the end of the request and the end of the previous one
(see `agent.CacheBreakpoints`). The cache covers tools, then the system prompt, then messages, so
anything that changes the tools or the system prompt starts it over: a search with
`LoadInToolList`, or a system prompt with the current time in it. `Usage` on
each assistant message reports `CacheReadTokens` and `CacheWriteTokens`.

### Images and files

A message is a list of parts. `UserText` is the short form for a single text:

```go
a.Prompt(ctx, agent.User(agent.Text("What's in this picture?"), agent.Image("image/png", png)))
a.Prompt(ctx, agent.User(agent.Text("Summarize this"), agent.File("report.pdf", "application/pdf", pdf)))
```

Which file types work depends on the model. You can also write a `provider.Part` yourself, for
example with a web address in `URL`. OpenAI fetches it; Claude and Gemini need the data, so there
the request fails with an error that says so. Tool results can only carry text to the model.

### Long conversations

Tell the loop how large the model's context window is, and it keeps conversations inside it:

```go
Loop: agent.LoopConfig{Compaction: agent.Compaction{ContextWindow: 200_000}}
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
part starts. Use `agent.LinkMessages` for messages you save yourself before `AppendMessages`.

- **Cost.** A compaction is one extra model call, and the cached conversation starts over after it.
  `Compaction.Model` can be a cheaper model; its window has to fit the conversation too.
- **Failure.** Without a complete summary the conversation stays as it was, and `compaction_end`
  carries the error.
- **Deferred tools** that were already found stay available.

## Optional packages

These are separate packages. The core never imports them.

### `prompt`: build a system prompt from parts

```go
sys := prompt.Build(prompt.Options{
    Instructions: "You are a support assistant for Acme.",
    Tools:        tools, // lists each tool's PromptSnippet and adds its PromptGuidelines
    Guidelines:   []string{"Confirm the order id before refunding."},
    Sections:     []prompt.Section{{Name: "policy", Body: refundPolicy}},
})
```

It adds no text of its own: `prompt.Build(prompt.Options{})` returns `""`. Deferred tools are skipped.

### `tools/coding`: file and shell tools

`read`, `write`, `edit`, `bash`, `grep`, `find` and `ls`, for agents that work on a codebase.
Add the ones you want:

```go
agent.Options{Tools: coding.Core(cwd)} // read, bash, edit, write
agent.Options{Tools: coding.All(cwd)}  // plus grep, find, ls
agent.Options{Tools: []agent.Tool{coding.Read(cwd), coding.Grep(cwd)}}
```

Output is truncated to 2000 lines or 50KB, and `bash` saves the full output to a temp file when it
truncates. `grep` and `find` use ripgrep when it's installed.

## Lower level

`agent.Agent` is a stateful wrapper that owns the transcript and the queues. To manage state
yourself, call the loop directly with `agent.RunLoop` / `agent.RunLoopContinue`, a `Context` and
a `LoopConfig`. To swap the model call, set `LoopConfig.Stream` (the default is `GoaiStream`).

## Development

```sh
go test ./...
ANTHROPIC_API_KEY=... go run ./examples/plain
ANTHROPIC_API_KEY=... go run ./examples/chat   # interactive: type, read the reply, type again
ANTHROPIC_API_KEY=... go run ./examples/chat-persist -resume last   # the same, saved to disk and resumable
ANTHROPIC_API_KEY=... go run ./examples/webchat   # in the browser: saved chats, change model mid-conversation
```
