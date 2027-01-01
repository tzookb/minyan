# Tools

How the model calls your code.

## Tools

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

Examples: [`tool-args`](../examples/tool-args) (arguments and validation),
[`tool-deps`](../examples/tool-deps) (injecting dependencies like a DB or API client),
[`tool-context`](../examples/tool-context) (per-request data like the user and device).

## Passing the user, device and other request data to tools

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
[`tool-deps`](../examples/tool-deps). Runnable version: [`tool-context`](../examples/tool-context).

## Approvals

Some calls should not run before a person has said yes. Mark the tool:

```go
deleteFile = deleteFile.RequireApproval()                 // every call
refund = minyan.RequireApprovalWhen(refund,               // or some of them
    func(ctx context.Context, a RefundArgs) bool { return a.Amount > 100 })
```

When the model calls it, the run ends with `ErrNeedsApproval`. `PendingApprovals` lists the calls, and
`Resume` goes on with one decision for each:

```go
reply, err := a.Prompt(ctx, "Refund order 1042")
if errors.Is(err, minyan.ErrNeedsApproval) {
    for _, call := range a.PendingApprovals() {
        fmt.Println(call.ID, call.Name, string(call.Arguments)) // show it to the person
    }
}

reply, err = a.Resume(ctx, minyan.Approve(id))
reply, err = a.Resume(ctx, minyan.ApproveWith(id, RefundArgs{OrderID: "1042", Amount: 50})) // with changes
reply, err = a.Resume(ctx, minyan.Deny(id, "It is past the 30 days")) // the model gets the reason
```

- **Later, or elsewhere.** What waits is part of the transcript. Save `a.Messages()`, and when the person
  answers, in another request or after a restart, make an agent from it and call `Resume`.
- **Other calls.** Calls of the same reply that need no approval run right away. With
  `ExecutionMode: minyan.Sequential` those after a waiting one don't run, and the model is told.
- **What runs.** An approved call runs with exactly the arguments that were shown, after your
  `BeforeToolCall` hooks. Changed arguments are checked against the schema and go through the hooks again,
  and the model is told about them.
- **Not everyone may approve.** An approval doesn't check who gave it. Check in your app, and in the tool,
  that this user may do this.
- **Meanwhile.** `Prompt` and `Continue` return `ErrNeedsApproval` until `Resume`. When the user writes
  something else instead, call `a.Steer(text)` and then `Resume` with `Deny`.
- **Once.** The decision joins the transcript before the tools run. If the app dies while one runs, nobody
  is asked again; `a.Continue` tells the model that it was interrupted. That needs the message saved as it
  arrives, on `message_end`. Two agents loaded from the same messages would both run the call, so let one
  request at a time work on a conversation.
- **Mismatch.** `Resume` returns `ErrApprovalMismatch`, and runs nothing, when a decision is missing or is
  for another call, or when changed arguments don't fit.
- **Streaming and structs.** `ResumeStream` and `ResumeAs` are to `Stream` and `PromptAs` what `Resume` is to
  `Prompt`.
- **Sub-agents** can't ask: [`plugins/subagents`](hooks-and-plugins.md#pluginssubagents-sub-agents-in-the-background)
  denies their calls that need approval.

To keep the run open and ask on the spot, as in a terminal, a `BeforeToolCall` hook is simpler: see the
[`Approval`](../examples/plugin/approval.go) plugin. Runnable version: [`examples/approvals`](../examples/approvals).

## Deferred tools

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
  (`.With(func(o *minyan.Options) { o.Loop.DeferredLoading = minyan.LoadInToolList })`). The model calls them like any
  other tool, which some models do more reliably for tools with large schemas, but every search
  that finds new tools costs one full cache miss.
- **Claude's own search.** Claude searches and calls the tool in one response, with no extra
  model call, and keeps the cache. goai doesn't say which vendor a model belongs to, so you turn
  it on:

  ```go
  support.With(func(o *minyan.Options) {
      o.Loop.NativeToolSearch = func(m provider.LanguageModel) *provider.ToolDefinition {
          d := anthropic.Tools.ToolSearchToolBM25()
          return &d // return nil for models without native search
      }
  })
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

See [`examples/deferred-tools`](../examples/deferred-tools).

## `mcp`: tools of MCP servers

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
minyan.Define(model).Tools(githubTools...).Tools(fileTools...)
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
  your UI, and the model sees them if you set [`ToolResultFiles`](models.md#images-and-files). `Details` is an
  `mcp.ResultDetails` with the structured result.
- **Lost connections.** Calls then fail and the model sees the error. It does not reconnect by
  itself: call `mcp.Connect` again.

Only tools are supported, not MCP prompts, resources or progress updates. `conn.Instructions()` has
the server's own usage text, in case you want it in the system prompt. See
[`examples/mcp`](../examples/mcp).

## `tools/coding`: file and shell tools

`read`, `write`, `edit`, `bash`, `grep`, `find` and `ls`, for agents that work on a codebase.
Add the ones you want:

```go
minyan.Define(model).Tools(coding.Core(cwd)...) // read, bash, edit, write
minyan.Define(model).Tools(coding.All(cwd)...)  // plus grep, find, ls
minyan.Define(model).Tools(coding.Read(cwd), coding.Grep(cwd))
```

Output is truncated to 2000 lines or 50KB, and `bash` saves the full output to a temp file when it
truncates. `grep` and `find` use ripgrep when it's installed. With or without it, they leave out what
`.gitignore` (in a git repository) and `.ignore` files exclude.

`read` also opens PNG, JPEG, GIF and WebP images up to 3.75MB. Set `LoopConfig.ToolResultFiles` for
the model to see them.
