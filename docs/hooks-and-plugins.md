# Hooks and plugins

How to change what the loop does.

## Hooks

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

See [`examples/agent-hooks`](../examples/agent-hooks).

## Plugins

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
- **Name clashes.** `Prompt` returns an error when two tools have the same name, the plugins' tools included.
- **State.** Write a function that returns the plugin, as above, and call it once per agent if the
  plugin keeps state for a conversation.

The library comes with [`plugins/telemetry`](#pluginstelemetry-opentelemetry-traces), which traces
runs with OpenTelemetry.

[`examples/plugin`](../examples/plugin) stacks four more on one agent. Copy the ones you need:

| Plugin | Does | Uses |
|---|---|---|
| [`TodoList`](../examples/plugin/todo.go) | plans work and goes on until every item is done | `Tools`, `SystemPrompt`, `GetFollowUpMessages` |
| [`Approval`](../examples/plugin/approval.go) | asks a person before risky tools run | `BeforeToolCall` |
| [`Budget`](../examples/plugin/budget.go) | stops a run that has used too many tokens | `WrapStream`, `OnEvent` |
| [`Tracing`](../examples/plugin/tracing.go) | logs requests, replies, tokens, latency and tool calls as JSON | `WrapStream`, `OnEvent` |

## `plugins/telemetry`: OpenTelemetry traces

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

It makes traces, not metrics. See [`examples/telemetry`](../examples/telemetry).

## Lower level

`minyan.Agent` is a stateful wrapper that owns the transcript and the queues. To manage state
yourself, call the loop directly with `minyan.RunLoop` / `minyan.RunLoopContinue`, a `Context` and
a `LoopConfig`. To swap the model call, set `LoopConfig.Stream` (the default is `GoaiStream`).
