# minyan: AI agents in Go

A small framework for teams building AI apps in Go. It gives you an agent loop with tools, hooks,
events and message queues, and no opinions about what your agent is for.

A minyan is the ten people it takes before things can start. Here you need one model and a prompt.

**Nothing is on by default.** A plain agent has no system prompt and no tools. Everything you
send to the model is something you added.

The LLM layer is [goai](https://github.com/zendev-sh/goai), so any goai provider works
(Anthropic, OpenAI, Google, Bedrock, Ollama, OpenRouter, and others).

```sh
go get github.com/tzookb/minyan
```

## The smallest agent

```go
import "github.com/tzookb/minyan"

a := minyan.New(minyan.Options{
    Model: anthropic.Chat("claude-opus-5-6", anthropic.WithAPIKey(apiKey)),
})

reply, err := a.Prompt(ctx, "Say hello in five words.")
if err != nil {
    log.Fatal(err)
}
fmt.Println(reply.Text())
```

`Prompt` returns when the run is over, with the last thing the assistant said, and an error if the
model call failed. The agent remembers the conversation: call `Prompt` again to go on.

That request carries one user message: no system prompt and no tool definitions.
See [`examples/plain`](examples/plain).

## Model credentials

You create the model, so you decide where its credentials come from. The agent never looks for any.

```go
// An API key from your config or secret store
anthropic.Chat("claude-opus-5-6", anthropic.WithAPIKey(key), anthropic.WithSkipEnvResolve())
openai.Chat(modelID, openai.WithAPIKey(key))

// Google Cloud Vertex AI, with a token source of your own
vertex.AnthropicChat("claude-opus-5-6",
    vertex.WithProject("my-project"), vertex.WithLocation("global"), vertex.WithTokenSource(ts))

// Amazon Bedrock, with any AWS credentials: IAM role, SSO, profile, fixed keys
cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion("us-east-1"), config.WithSharedConfigProfile("prod"))
bedrock.AnthropicChat("global.anthropic.claude-opus-5-6", bedrockauth.Options(cfg)...)

// Amazon Bedrock, with a Bedrock API key
bedrock.AnthropicChat("global.anthropic.claude-opus-5-6", bedrock.WithRegion("us-east-1"), bedrock.WithBearerToken(key))
```

- **Environment variables are only a fallback.** goai's providers read them (`ANTHROPIC_API_KEY`,
  `OPENAI_API_KEY` and so on) for what you leave out. That includes the endpoint, such as
  `OPENAI_BASE_URL`; set `WithBaseURL` to rule that out. `anthropic.WithSkipEnvResolve()` turns the
  fallback off for Anthropic. An empty string can count as left out, so check your config first.
- **Vertex.** Without `WithTokenSource` it uses Google's Application Default Credentials. For a
  service account key, see [`examples/auth`](examples/auth).
- **Bedrock.** Use this repo's [`bedrockauth`](bedrockauth) rather than `bedrock.WithAccessKey`. It
  asks your `aws.Config` for credentials on every request, so temporary ones are renewed, and AWS
  keys in the environment can't replace or mix with the ones you chose.
- **Keys that change, or one per customer.** Most providers take a `provider.TokenSource` in
  `WithTokenSource`. It is asked on every request, with the `ctx` you passed to `a.Prompt`:

  ```go
  type customerKeys struct{ vault *Vault }

  func (k customerKeys) Token(ctx context.Context) (string, error) {
      return k.vault.AnthropicKey(ctx, CustomerFrom(ctx))
  }

  anthropic.Chat("claude-opus-5-6", anthropic.WithTokenSource(customerKeys{vault}))
  ```

  For tokens that expire, `provider.CachedTokenSource` keeps one until then. It holds a single
  token, so don't use it for keys that differ per customer.

[`examples/auth`](examples/auth) picks the provider and credentials from a config file.

## Adding things

Each capability is a field you set or a function you call.

| You want | Add |
|---|---|
| Your own API keys, Vertex or Bedrock | options on the model (see [above](#model-credentials)) |
| A system prompt | `minyan.Options{SystemPrompt: "..."}`, or `a.SetSystemPrompt(...)` later |
| Tools | `minyan.Options{Tools: []minyan.Tool{...}}`, or `a.SetTools(...)`; build them with `minyan.NewTool` |
| Tools of an MCP server | `mcp.Connect(...)` and `conn.Tools(ctx)` (see [below](#mcp-tools-of-mcp-servers)) |
| The current user or device in tools | a value on the `ctx` you pass to `a.Prompt(ctx, ...)` |
| Earlier conversation | `minyan.Options{Messages: ...}`, or `a.AppendMessages(...)` |
| Reasoning | `ThinkingLevel` and the options it stands for (see [below](#reasoning)) |
| Hooks | `minyan.Options{Loop: minyan.LoopConfig{...}}` (see below) |
| Tools and hooks that belong together | `minyan.Options{Plugins: []minyan.Plugin{...}}` (see [below](#plugins)) |
| OpenTelemetry traces | `Plugins: []minyan.Plugin{telemetry.New(...)}` (see [below](#pluginstelemetry-opentelemetry-traces)) |
| The answer as a Go struct | `minyan.PromptAs[Trip](ctx, a, "...")` (see [below](#answers-as-go-structs)) |
| A limit on model calls per prompt | `minyan.Options{Loop: minyan.LoopConfig{MaxTurns: 20}}` (see [below](#limiting-a-run)) |
| Live output | `for e, err := range a.Stream(ctx, question) { fmt.Print(e.TextDelta()) }`, or `a.Subscribe` |

### Tools

Write the arguments as a struct and the tool as a function:

```go
type WeatherArgs struct {
    City string `json:"city" desc:"City name, e.g. Lisbon"`
    Unit string `json:"unit,omitempty" enum:"c,f"`
}

weather := minyan.NewTool("get_weather", "Current weather for a city",
    func(ctx context.Context, a WeatherArgs) (string, error) {
        return "Sunny, 22°C in " + a.City, nil
    })
```

- **Arguments.** `NewTool` generates the JSON Schema from the struct. A field is required unless
  it's a pointer or `omitempty`. `desc` tells the model what it's for and `enum` lists the allowed
  values. Use `struct{}` for a tool without arguments. A type it can't describe panics at startup.
- **More options.** `NewTool` returns a `minyan.Tool`, so set anything else on it, for example
  `weather.Deferred = true`.
- **Full control.** To stream progress, read the call ID or write the schema by hand, build the
  `minyan.Tool` yourself and set `Execute`. `minyan.SchemaFor[WeatherArgs]()` gives you the schema.
- **Validation.** Arguments are checked against `Parameters` before your function runs. A call that
  fails validation never reaches it; the model gets the error back and can retry.
- **Results.** Return the text for the model, or an error: the model sees it and can try again.
  To add more, return a `minyan.ToolResult` instead of a string. Its `Content` goes to the model
  and can hold images and files; `Details` is for your logs and UI and is never sent. If every result in a batch sets `Terminate`, the run stops.
- **Execution.** Tool calls in one turn run in parallel by default. Set
  `ExecutionMode: minyan.Sequential` on a tool to run the batch one call at a time.

Examples: [`tool-args`](examples/tool-args) (arguments and validation),
[`tool-deps`](examples/tool-deps) (injecting dependencies like a DB or API client),
[`tool-context`](examples/tool-context) (per-request data like the user and device).

### Answers as Go structs

`PromptAs` is `Prompt` for an answer your code can use. It takes the same struct tags as `NewTool`:

```go
type Trip struct {
    City string `json:"city" desc:"Where to, e.g. Lisbon"`
    Days int    `json:"days"`
    Mood string `json:"mood,omitempty" enum:"calm,busy"`
}

trip, err := minyan.PromptAs[Trip](ctx, a, "Plan me a weekend by the sea")
fmt.Println(trip.City, trip.Days)
```

- **The run** is a normal one: the agent can use its tools first, attachments work, and the reply joins
  the transcript, as JSON.
- **The check.** The vendor gets the schema and the reply is checked against it. A reply that doesn't
  fit, because the model declined, ran out of tokens or broke the schema, is an `*minyan.OutputError`
  with that reply in `Reply`. Nothing is retried for you.
- **Optional fields.** Make a field optional when the prompt may not say what goes in it. For a
  required one the model can make something up.
- **Types.** The answer is a struct; put a list in a field. Maps, `any` and `json.RawMessage` panic,
  because vendors can't promise their shape.
- **Vendors.** The model has to support structured output. Gemini combines it with tools from Gemini 3
  on. `bedrock.Chat` and MiniMax can't combine it with tools, so there `PromptAs` returns an error; for
  Claude on Bedrock use `bedrock.AnthropicChat`.
- **Caching.** On Claude, changing the schema between requests, or going from `Prompt` to `PromptAs`,
  starts the prompt cache over.

### Reasoning

`ThinkingLevel` does nothing by itself: vendors name their reasoning options differently, so you
say what a level means for your model in `ThinkingOptions`.

```go
minyan.Options{
    ThinkingLevel: minyan.ThinkingHigh,
    Loop: minyan.LoopConfig{StreamOptions: minyan.StreamOptions{
        ThinkingOptions: func(l minyan.ThinkingLevel) map[string]any {
            return map[string]any{"effort": string(l)} // Claude; for OpenAI the key is "reasoning_effort"
        },
    }},
}
```

Which levels a model accepts is up to the vendor. `ThinkingOptions` is not called for `ThinkingOff`.

### Passing the user, device and other request data to tools

Put it on the `ctx` you pass to `Prompt`. The same `ctx` reaches every tool and hook of that run:

```go
type Request struct {
    User   User   // ID, Name
    Device Device // Mobile, Browser, IP
}

type requestKey struct{}

func WithRequest(ctx context.Context, req Request) context.Context {
    return context.WithValue(ctx, requestKey{}, req)
}

func RequestFrom(ctx context.Context) (Request, bool) {
    req, ok := ctx.Value(requestKey{}).(Request)
    return req, ok
}

// In a tool:
req, ok := RequestFrom(ctx)

// When you prompt:
a.Prompt(WithRequest(ctx, Request{User: user, Device: device}), question)
```

Don't make the user ID a tool argument: the model writes the arguments, so it could be talked into
using someone else's ID. For things the whole app shares, such as a database, see
[`tool-deps`](examples/tool-deps). Runnable version: [`tool-context`](examples/tool-context).

### Deferred tools

With many tools, their definitions fill the context and the model picks worse. Set
`Deferred: true` on the ones it rarely needs, and keep the few it uses all the time loaded:

```go
Tools: []minyan.Tool{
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
  (`Loop: minyan.LoopConfig{DeferredLoading: minyan.LoadInToolList}`). The model calls them like any
  other tool, which some models do more reliably for tools with large schemas, but every search
  that finds new tools costs one full cache miss.
- **Claude's own search.** Claude searches and calls the tool in one response, with no extra
  model call, and keeps the cache. goai doesn't say which vendor a model belongs to, so you turn
  it on:

  ```go
  Loop: minyan.LoopConfig{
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

`minyan.LoopConfig` holds lists of hooks. Each list runs in order.

| Hook | Runs | Can |
|---|---|---|
| `BeforeToolCall` | before each tool call | block the call (first block wins) or rewrite its arguments |
| `AfterToolCall` | after each tool call | override fields of the result |
| `WrapToolCall` | around each tool that runs | change the `ctx` it gets, time it, call it again |
| `TransformContext` | before each model call | prune or inject messages; each hook gets the previous one's output |
| `ConvertToLLM` | before each model call | control exactly which messages are sent (single function) |
| `FinishTurn` | after each turn | continue or end the run (end wins) |
| `PrepareNextTurn` | before the next turn | swap model, context or thinking level |
| `GetSteeringMessages`, `GetFollowUpMessages` | between turns | feed in messages from your own sources |

```go
minyan.New(minyan.Options{
    Model: model,
    Tools: tools,
    Loop: minyan.LoopConfig{
        BeforeToolCall: []minyan.BeforeToolCallHook{
            func(ctx context.Context, c minyan.ToolCallContext) *minyan.BeforeToolCallResult {
                if c.ToolCall.Name == "delete_account" {
                    return minyan.Block("needs approval")
                }
                return nil
            },
        },
    },
})
```

See [`examples/agent-hooks`](examples/agent-hooks).

### Plugins

When tools, hooks and instructions belong together, put them in a `minyan.Plugin` and add them all
at once:

```go
func Billing(db *sql.DB) minyan.Plugin {
    return minyan.Plugin{
        Name:           "billing",
        SystemPrompt:   "Amounts are in cents.",
        Tools:          []minyan.Tool{findInvoice(db), refund(db)},
        BeforeToolCall: []minyan.BeforeToolCallHook{refundLimit(db)},
        OnEvent:        func(e minyan.Event) { /* metrics, audit log */ },
    }
}

minyan.New(minyan.Options{Model: model, Plugins: []minyan.Plugin{Billing(db), TodoList()}})
```

- **Fields.** All are optional. A plugin can have every hook in the table above except
  `ConvertToLLM`, which there is only one of.
- **Order.** The plugins' hooks run first, in the order you list them, and your own in `Loop` run last.
  So your `BeforeToolCall` sees the final arguments and your `AfterToolCall` has the last word.
- **The model call.** `WrapStream` wraps the call itself: it gets the exact request, after all hooks,
  and the whole reply. Use it for logging, limits or a fallback model. The first plugin is the outermost.
- **The tool call.** `WrapToolCall` wraps the execution of every tool that gets to run. It can change
  the `ctx` the tool gets, for a deadline or a trace span, or call it again. Calls can run in parallel.
- **All tools.** Hooks see every tool call, not only those of their plugin. Check `c.ToolCall.Name`.
- **Changes.** `SetTools` and `SetSystemPrompt` replace your own tools and prompt. The plugins' stay.
- **Name clashes.** `Prompt` returns an error when a plugin's tool has a name that is already taken.
- **State.** Write a function that returns the plugin, as above, and call it once per agent if the
  plugin keeps state for a conversation.

The library comes with [`plugins/telemetry`](#pluginstelemetry-opentelemetry-traces), which traces
runs with OpenTelemetry.

[`examples/plugin`](examples/plugin) stacks four more on one agent. Copy the ones you need:

| Plugin | Does | Uses |
|---|---|---|
| [`TodoList`](examples/plugin/todo.go) | plans work and goes on until every item is done | `Tools`, `SystemPrompt`, `GetFollowUpMessages` |
| [`Approval`](examples/plugin/approval.go) | asks a person before risky tools run | `BeforeToolCall` |
| [`Budget`](examples/plugin/budget.go) | stops a run that has used too many tokens | `WrapStream`, `OnEvent` |
| [`Tracing`](examples/plugin/tracing.go) | logs requests, replies, tokens, latency and tool calls as JSON | `WrapStream`, `OnEvent` |

### Events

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

### Steering and follow-ups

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
one". [`examples/steer`](examples/steer) shows all of this in a terminal. [`examples/webchat`](examples/webchat)
keeps a queue of its own through the `GetSteeringMessages` hook, so its page can show what is waiting.

### Errors

When a model call fails or the run is aborted, `Prompt` and `Continue` return an `*minyan.RunError`:

```go
reply, err := a.Prompt(ctx, question)
var failed *minyan.RunError
switch {
case errors.Is(err, context.Canceled):         // a.Abort(), or ctx was canceled
case errors.Is(err, context.DeadlineExceeded): // ctx timed out
case errors.As(err, &failed):                  // the model call failed: failed.Message says why
}
```

`reply` then holds what had arrived. The failed turn is also in the transcript, as an assistant message with `StopReason` set to `error`
or `aborted`, and the next `Prompt` carries on from there. A tool that fails doesn't end the run:
the model gets the error.

### Limiting a run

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

### Partial replies

A reply that was stopped, by leaving a `Stream` loop, `a.Abort()`, a canceled `ctx` or a failed
model call, stays in `a.Messages()` as far as it got, with `StopReason` set to `aborted` or `error`.
You decide whether to save it. When the conversation goes on, the model sees only its text:
unfinished tool calls and reasoning are left out.

If the user leaving is what canceled `ctx`, save with another one, such as `context.WithoutCancel(ctx)`.

The transcript is in memory, so a crash loses the reply being written. To keep it, save a draft
now and then: `Message` on each `message_update` event is the whole reply so far.
[`examples/partial-reply`](examples/partial-reply) does both.

### Saving a conversation and prompt caching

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

### Images and files

Attach them after the text:

```go
a.Prompt(ctx, "What's in this picture?", minyan.Image("image/png", png))
a.Prompt(ctx, "Summarize this", minyan.File("report.pdf", "application/pdf", pdf))
```

A message is a list of parts. To choose their order, or to send several messages at once, build
the `minyan.Message` yourself and pass it to `a.Send`.

Which file types work depends on the model. You can also write a `minyan.Part` yourself, for
example with a web address in `URL`. OpenAI fetches it; Claude and Gemini need the data, so there
the request fails with an error that says so. Tool results only
carry text to the model, unless you set `LoopConfig.ToolResultFiles`: then it also gets the images
and files a tool returns.

### Long conversations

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

#### Loading only the end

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

#### Good to know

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
minyan.Options{Tools: coding.Core(cwd)} // read, bash, edit, write
minyan.Options{Tools: coding.All(cwd)}  // plus grep, find, ls
minyan.Options{Tools: []minyan.Tool{coding.Read(cwd), coding.Grep(cwd)}}
```

Output is truncated to 2000 lines or 50KB, and `bash` saves the full output to a temp file when it
truncates. `grep` and `find` use ripgrep when it's installed.

### `bedrockauth`: AWS credentials for Amazon Bedrock

`bedrockauth.Options(cfg)` makes a goai Bedrock model use an `aws.Config`. See
[Model credentials](#model-credentials).

### `plugins/telemetry`: OpenTelemetry traces

```go
minyan.Options{Plugins: []minyan.Plugin{
    telemetry.New(telemetry.Options{AgentName: "support", Provider: "anthropic"}),
}}
```

Every run becomes one tree of spans, with the attribute names of OpenTelemetry's
[GenAI conventions](https://github.com/open-telemetry/semantic-conventions-genai):

```
POST /chat                       your own span, from the ctx you pass to a.Prompt
└── invoke_agent support         tokens of the whole run, error
    ├── chat claude-opus-5-6     tokens, time to first chunk, finish reason, error
    ├── execute_tool find_order  whether it failed
    │   └── SELECT orders        spans the tool makes with its ctx, also those of agents it runs
    └── chat claude-opus-5-6
```

- **Setup.** The plugin only creates spans. Your app sets up the OpenTelemetry SDK and its exporter.
  The global tracer provider is used unless you set `TracerProvider`.
- **Content.** Prompts, replies, tool arguments and results are left out. `CaptureContent: true`
  records them, which puts whole conversations in your traces. Attached files are never recorded.
- **State.** Call `telemetry.New` once per agent, and list it after your other plugins.
- **Stability.** The conventions are still in development, so attribute names can change.

It makes traces, not metrics. See [`examples/telemetry`](examples/telemetry).

### `mcp`: tools of MCP servers

Connect to a server and add its tools like any others:

```go
github, err := mcp.Connect(ctx, mcp.Server{
    Name:     "github", // tools are named github__create_issue and so on
    URL:      "https://api.githubcopilot.com/mcp/",
    Headers:  map[string]string{"Authorization": "Bearer " + token},
    Deferred: true,
})
if err != nil {
    log.Fatal(err)
}
defer github.Close()

files, err := mcp.Connect(ctx, mcp.Server{
    Name:    "files",
    Command: []string{"npx", "-y", "@modelcontextprotocol/server-filesystem", dir},
})
// ...
githubTools, err := github.Tools(ctx)
fileTools, err := files.Tools(ctx)
minyan.Options{Tools: slices.Concat(githubTools, fileTools)}
```

- **Many tools.** Set `Deferred: true` for servers with a large catalog. Their tools then work like
  any [deferred tools](#deferred-tools) and the prompt cache is kept.
- **Changing tools.** The list you got stays as it is. Call `conn.Tools` again and pass the result to
  `a.SetTools` to pick up changes; if anything changed, the cache starts over.
- **Hooks.** MCP tools run through your hooks and events under their full name. To leave tools out,
  filter the slice.
- **Credentials per user.** Tool calls use the `ctx` you pass to `a.Prompt`, so one connection can
  serve many users: set `HTTPClient` with a `Transport` that reads the user from the request's
  context. For OAuth, pass one of the [MCP SDK's](https://github.com/modelcontextprotocol/go-sdk)
  transports in `Transport`.
- **Local servers** don't inherit your environment, only `PATH`, `HOME` and the like. Pass what they
  need in `Env`.
- **Results.** The model gets the text, cut at 50KB (`MaxResultBytes`). Images stay in `Content` for
  your UI, and `Details` is an `mcp.ResultDetails` with the structured result.
- **Lost connections.** Calls then fail and the model sees the error. It does not reconnect by
  itself: call `mcp.Connect` again.

Only tools are supported, not MCP prompts, resources or progress updates. `conn.Instructions()` has
the server's own usage text, in case you want it in the system prompt. See
[`examples/mcp`](examples/mcp).

## Building your own app

The library has no UI, server or storage. Your app calls `Prompt` or `Stream`, listens with `Subscribe`, and
saves `a.Messages()` where it likes. Two examples show both ends:

- [`examples/http-api`](examples/http-api): a backend in one file, with a JSON endpoint and a
  streaming one.
- [`examples/webchat`](examples/webchat): a full chat app. Its page, API and file format are its own
  choices, made with the same public API you have.

Create one `Agent` per conversation; it runs one prompt at a time.

## Lower level

`minyan.Agent` is a stateful wrapper that owns the transcript and the queues. To manage state
yourself, call the loop directly with `minyan.RunLoop` / `minyan.RunLoopContinue`, a `Context` and
a `LoopConfig`. To swap the model call, set `LoopConfig.Stream` (the default is `GoaiStream`).

## Development

```sh
go test ./...
ANTHROPIC_API_KEY=... go run ./examples/plain
go run ./examples/auth -config model.json   # credentials from a config: Anthropic, Vertex or Bedrock
ANTHROPIC_API_KEY=... go run ./examples/tool-args   # define a tool with NewTool
ANTHROPIC_API_KEY=... go run ./examples/tool-context   # give tools the current user and device
ANTHROPIC_API_KEY=... go run ./examples/plugin   # four plugins on one agent: to-do list, approval, token budget, tracing
ANTHROPIC_API_KEY=... go run ./examples/telemetry   # OpenTelemetry spans of a run, printed
ANTHROPIC_API_KEY=... go run ./examples/mcp   # tools of an MCP server
ANTHROPIC_API_KEY=... go run ./examples/chat   # interactive: type, read the reply, type again
ANTHROPIC_API_KEY=... go run ./examples/chat-persist -resume last   # the same, saved to disk and resumable
ANTHROPIC_API_KEY=... go run ./examples/steer   # type while it replies: steer, queue or interrupt
ANTHROPIC_API_KEY=... go run ./examples/partial-reply "Tell me a long story"   # keep replies that were stopped, even by a crash
ANTHROPIC_API_KEY=... go run ./examples/http-api   # a backend service: JSON and streaming endpoints
ANTHROPIC_API_KEY=... go run ./examples/webchat   # in the browser: saved chats, attach files, change model mid-conversation
```

## License

[Apache 2.0](LICENSE)
