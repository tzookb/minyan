# minyan: AI agents in Go, on any model

A small Go library for app developers who want to talk to AI. Pick a model from any vendor, add your
own tools, and get an agent that remembers the conversation, streams its replies and runs the tools.

```sh
go get github.com/tzookb/minyan
```

```go
package main

import (
    "context"
    "fmt"
    "log"

    "github.com/tzookb/minyan"
    "github.com/zendev-sh/goai/provider/openai"
)

type WeatherArgs struct {
    City string `json:"city" desc:"City name, e.g. Lisbon"`
}

func main() {
    weather := minyan.NewTool("get_weather", "Current weather for a city",
        func(ctx context.Context, a WeatherArgs) (string, error) {
            return "Light rain, 16°C in " + a.City, nil // call your own code here
        })

    a := minyan.Define(openai.Chat("gpt-6.3-astra")). // reads OPENAI_API_KEY
        System("Answer in one or two sentences.").
        Tools(weather).
        New()

    reply, err := a.Prompt(context.Background(), "Do I need an umbrella in Lisbon?")
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(reply.Text())
}
```

`Prompt` returns when the run is over, tool calls included, with the last thing the assistant said.
Call it again to go on with the conversation.

An agent is defined one setting after the other. A definition never changes, so you can keep it in a
variable, make an agent from it for every conversation, and derive others from it:

```go
var support = minyan.Define(model).System("You answer questions about orders.").Tools(findOrder, refund).MaxTurns(20)

chat := support.New()                       // one agent per conversation
reply, err := support.Prompt(ctx, question) // or a single question
careful := support.Thinking(minyan.ThinkingHigh)
```

`minyan.New(minyan.Options{...})` takes the same settings as a struct.

**Nothing is on by default.** An agent has no system prompt and no tools until you add them, so
everything sent to the model is something you put there.

## Any vendor

To change vendors, change the model. Your tools, hooks and the rest of your app stay as they are.

```go
openai.Chat("gpt-6.3-astra")          // OPENAI_API_KEY
anthropic.Chat("claude-opus-5-6")     // ANTHROPIC_API_KEY
google.Chat("gemini-3.8-flash")       // GEMINI_API_KEY
ollama.Chat("llama3.2")               // a model on your own machine, no key
compat.Chat(modelID, compat.WithBaseURL(url), compat.WithAPIKey(key)) // any OpenAI-compatible API
```

The models come from [goai](https://github.com/zendev-sh/goai), which also covers Azure, Amazon
Bedrock, Vertex AI, OpenRouter, Mistral, Groq, xAI, DeepSeek and more: each is a package under
`github.com/zendev-sh/goai/provider`. Models differ in what they support, such as tools, images or
reasoning. [Models and credentials](docs/models.md) covers keys from your own config, one key per
customer, cloud credentials, reasoning and attachments.

## Stream the reply

```go
for e, err := range a.Stream(ctx, "And tomorrow?") {
    if err != nil {
        return err
    }
    fmt.Print(e.TextDelta())
}
```

## What you can add

| You want | Add | Guide |
|---|---|---|
| A system prompt | `.System("...")` | [`prompt` package](docs/conversations.md#prompt-build-a-system-prompt-from-parts) |
| Tools | `minyan.NewTool(...)` in `.Tools(...)` | [Tools](docs/tools.md#tools) |
| The current user in a tool | a value on the `ctx` you pass to `Prompt` | [Request data](docs/tools.md#passing-the-user-device-and-other-request-data-to-tools) |
| Many tools, without filling the context | `Deferred: true` on a tool | [Deferred tools](docs/tools.md#deferred-tools) |
| Tools of an MCP server | `mcp.Connect(...)` and `conn.Tools(ctx)` | [MCP](docs/tools.md#mcp-tools-of-mcp-servers) |
| File and shell tools | `coding.Core(dir)` | [Coding tools](docs/tools.md#toolscoding-file-and-shell-tools) |
| The answer as a Go struct | `minyan.PromptAs[Trip](ctx, a, "...")` | [Answers as Go structs](docs/models.md#answers-as-go-structs) |
| Images and files | `a.Prompt(ctx, "What's this?", minyan.Image("image/png", png))` | [Attachments](docs/models.md#images-and-files) |
| Reasoning | `.Thinking(minyan.ThinkingHigh)` | [Reasoning](docs/models.md#reasoning) |
| To save and resume a chat | `a.Messages()`, `.New(saved...)` | [Saving](docs/conversations.md#saving-a-conversation-and-prompt-caching) |
| Chats longer than the context window | `.ContextWindow(200_000)` | [Long conversations](docs/conversations.md#long-conversations) |
| Messages while the model is busy | `a.Steer`, `a.FollowUp`, `a.Abort` | [Steering](docs/conversations.md#steering-and-follow-ups) |
| A limit on model calls per prompt | `.MaxTurns(20)` | [Limits](docs/conversations.md#limiting-a-run) |
| A person to approve a tool call, now or days later | `tool.RequireApproval()`, `a.Resume(...)` | [Approvals](docs/tools.md#approvals) |
| To block or change tool calls | `.BeforeToolCall(...)` and other hooks | [Hooks](docs/hooks-and-plugins.md#hooks) |
| Tools and hooks that belong together | a `minyan.Plugin` | [Plugins](docs/hooks-and-plugins.md#plugins) |
| Sub-agents that work in the background | `subagents.New(...)` in `.Plugin(...)` | [Sub-agents](docs/hooks-and-plugins.md#pluginssubagents-sub-agents-in-the-background) |
| OpenTelemetry traces | `telemetry.New(...)` in `.Plugin(...)` | [Telemetry](docs/hooks-and-plugins.md#pluginstelemetry-opentelemetry-traces) |

The guides are [Models and credentials](docs/models.md), [Tools](docs/tools.md),
[Conversations](docs/conversations.md) and [Hooks and plugins](docs/hooks-and-plugins.md). The full
API is on [pkg.go.dev](https://pkg.go.dev/github.com/tzookb/minyan).

## Building your own app

The library has no UI, server or storage. Your app calls `Prompt` or `Stream`, and saves
`a.Messages()` where it likes. Create one `Agent` per conversation; it runs one prompt at a time.

For a backend in one file, with a JSON endpoint and a streaming one, see
[`examples/http-api`](examples/http-api).

## Apps

This repo also holds complete apps built on the library. They use the same public API you have.

- [Desktop chat](apps/desktop): a chat app for Mac, Windows and Linux, with your own keys or local models,
  and MCP tools.
- [Web chat](apps/web): a chat in the browser, with saved conversations, attached files and
  a model you can change mid-conversation. Run it with `go -C apps/web run .`.

## Examples

Small programs, one idea each. Clone the repo and run them from its root. They use Claude, so set
`ANTHROPIC_API_KEY`, or change the model in `main.go`.

| Run | Shows |
|---|---|
| `go run ./examples/plain` | the smallest agent: a model and a prompt |
| `go run ./examples/auth -config model.json` | credentials from a config file: Anthropic, Vertex or Bedrock |
| `go run ./examples/tool-args` | defining a tool with `NewTool` |
| `go run ./examples/tool-deps` | giving tools a database or API client |
| `go run ./examples/tool-context` | giving tools the current user and device |
| `go run ./examples/approvals "Refund order 1042"` | a tool that waits for a person, also across restarts |
| `go run ./examples/deferred-tools` | tools the model searches for |
| `go run ./examples/mcp` | tools of an MCP server |
| `go run ./examples/agent-hooks` | hooks around tool calls |
| `go run ./examples/plugin` | four plugins on one agent: to-do list, approval, token budget, tracing |
| `go run ./examples/subagents` | an agent that hands work to others in the background |
| `go run ./examples/telemetry` | OpenTelemetry spans of a run, printed |
| `go run ./examples/chat` | an interactive chat in the terminal |
| `go run ./examples/chat-persist -resume last` | the same, saved to disk and resumable |
| `go run ./examples/steer` | typing while it replies: steer, queue or interrupt |
| `go run ./examples/partial-reply "Tell me a long story"` | keeping replies that were stopped, even by a crash |
| `go run ./examples/http-api` | a backend service: JSON and streaming endpoints |

## Development

```sh
go test ./...
```

The name: a minyan is the ten people it takes before things can start. Here you need one model and a
prompt.

## License

[Apache 2.0](LICENSE)
