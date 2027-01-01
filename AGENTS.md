# Working on minyan

A Go library for building AI agents. The package is `minyan`, at the root of the module:

```go
import "github.com/tzookb/minyan"
```

## The API in one screen

```go
weather := minyan.NewTool("get_weather", "Current weather for a city",
    func(ctx context.Context, a WeatherArgs) (string, error) { return "Sunny in " + a.City, nil })

support := minyan.Define(model).System("...").Tools(weather).Temperature(0.2)  // a value; methods return a new one
a := support.New()                                               // one agent per conversation
a = minyan.New(minyan.Options{Model: model, SystemPrompt: "...", Tools: []minyan.Tool{weather}}) // the same as a struct
a.Subscribe(func(e minyan.Event) { fmt.Print(e.TextDelta()) })  // stream the reply

reply, err := a.Prompt(ctx, "Umbrella today?")                  // blocks until the run ends
for e, err := range a.Stream(ctx, "Umbrella today?") { ... }    // Prompt, as an iterator over its events
reply, err = a.Prompt(ctx, "What is this?", minyan.Image("image/png", png))
reply, err = a.Send(ctx, msgs...)                               // messages you built yourself
trip, err := minyan.PromptAs[Trip](ctx, a, "Plan a weekend")     // the answer as a Go struct
a.Steer("Celsius, please"); a.FollowUp("And tomorrow?")         // while a run is in flight
minyan.LoopConfig{MaxTurns: 20}                                 // Options.Loop; past it, Prompt returns ErrMaxTurns
refund = refund.RequireApproval()                               // the run stops with ErrNeedsApproval
reply, err = a.Resume(ctx, minyan.Approve(a.PendingApprovals()[0].ID)) // also on an agent loaded from saved messages
a.Messages()                                                    // the transcript; saves as JSON
```

A tool returns a `string`, or a `minyan.ToolResult` when it also has `Details` or files. It reports a
failure by returning an error.

## Where things are

| File | Holds |
|---|---|
| `agent.go` | `Agent`: transcript, queues, `Prompt`, `Stream`, `Send`, `Continue` |
| `definition.go` | `Define`: the same settings as `Options`, chained |
| `approval.go` | tool calls that wait for a person: `PendingApprovals`, `Resume` |
| `errors.go` | every error an app can check for, except `OutputError`, `ErrNothingToCompact` and those of approvals |
| `loop.go` | `RunLoop`: turns and the hooks around them |
| `toolcalls.go` | runs the tool calls of a reply: arguments, hooks, parallel or in order |
| `types.go` | `Message`, `Tool`, `Event`, `LoopConfig` and the hook types |
| `newtool.go`, `schema.go` | `NewTool` and JSON Schema from structs; argument validation |
| `output.go` | `PromptAs`: answers as Go structs |
| `parts.go` | `Text`, `Image`, `File` and their JSON form |
| `thinking.go` | what a `ThinkingLevel` stands for at each vendor |
| `convert.go` | transcript messages as the vendors get them |
| `stream.go`, `caching.go`, `servercalls.go` | the model call through goai, prompt caching, the vendor's own tool calls |
| `deferred.go` | tools the model searches for |
| `compaction.go` | summaries of long conversations; `LoadRecent` |
| `plugin.go` | `Plugin`: tools and hooks that belong together |
| `mcp/`, `prompt/`, `tools/coding/`, `bedrockauth/`, `plugins/telemetry/`, `plugins/subagents/` | optional packages; the root never imports them |
| `docs/` | the guides; `README.md` is only the way in |
| `examples/` | runnable programs, one idea each |
| `apps/` | full apps built on the library, each its own Go module; see `apps/README.md` |

## Rules

- The library never imports from `apps/`, and stays at the root so that its import path is stable.
- Nothing is on by default: no hidden system prompt, tools or environment lookups.
- The JSON form of `Message`, `Part` and `Event` is saved to disk by apps. Don't change it.
- Keep requests byte-stable between turns. Anything that reorders tools or rewrites earlier
  messages throws away the prompt cache.
- A new setting in `Options` or `LoopConfig` that many apps need gets a method on `Definition`.
- Hooks and subscribers run without the agent's lock held.
- Tests script the model with `LoopConfig.Stream`, so they need no API key.
- A reply that is not complete must end as a `RunError`, never as a finished answer. `errors_test.go`
  checks this against each wire format.
- When the public API changes, update the guide in `docs/`, `example_test.go` and
  this file with it, and `README.md` if it shows that part.
- Works on every vendor by default. What only one vendor can do is opt-in, and its guide says so.

Check your work with `gofmt -l . && go vet ./... && go test -race ./...`. That skips the apps, which are
modules of their own: run the last two in `apps/chat`, `apps/web` and `apps/desktop/app` as well, since library
changes can break them.
