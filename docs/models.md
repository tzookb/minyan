# Models and credentials

How to choose a model, and where its credentials come from.

## Choosing a vendor

A model comes from a [goai](https://github.com/zendev-sh/goai) provider, a package under
`github.com/zendev-sh/goai/provider`. The rest of your code is the same for all of them.

| Vendor | Model | Key read from the environment |
|---|---|---|
| OpenAI | `openai.Chat("gpt-6.3-astra")` | `OPENAI_API_KEY` |
| Anthropic | `anthropic.Chat("claude-opus-5-6")` | `ANTHROPIC_API_KEY` |
| Google Gemini | `google.Chat("gemini-3.8-flash")` | `GEMINI_API_KEY` or `GOOGLE_GENERATIVE_AI_API_KEY` |
| OpenRouter | `openrouter.Chat(modelID)` | `OPENROUTER_API_KEY` |
| Mistral, Groq, xAI, DeepSeek | `mistral.Chat(modelID)` and so on | `MISTRAL_API_KEY` and so on |
| Azure, Vertex AI, Amazon Bedrock | `azure.Chat`, `vertex.Chat`, `bedrock.Chat` | see [below](#model-credentials) |
| Ollama, on your own machine | `ollama.Chat("llama3.2")` | none |
| Any OpenAI-compatible API | `compat.Chat(modelID, compat.WithBaseURL(url))` | none: use `compat.WithAPIKey` |

Vendors retire model IDs, so check their list for the current ones.

These parts depend on the vendor:

- **[Reasoning](#reasoning)**: `ThinkingLevel` works on most vendors, each in its own way.
- **[Attachments](#images-and-files)**: which file types and web addresses work.
- **[Native tool search](tools.md#deferred-tools)**: Claude only. The default search works on every
  model that can call tools.
- **[Cache markers](conversations.md#saving-a-conversation-and-prompt-caching)**: made for Claude.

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
  service account key, see [`examples/auth`](../examples/auth).
- **Bedrock.** Use this repo's [`bedrockauth`](../bedrockauth) rather than `bedrock.WithAccessKey`. It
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

[`examples/auth`](../examples/auth) picks the provider and credentials from a config file.

## Answers as Go structs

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
  fit, because the model declined in words, ran out of tokens or broke the schema, is an
  `*minyan.OutputError` with that reply in `Reply`. A reply that the vendor blocked is an
  `ErrContentFilter`, as with `Prompt`. Nothing is retried for you.
- **Optional fields.** Make a field optional when the prompt may not say what goes in it. For a
  required one the model can make something up.
- **Types.** The answer is a struct; put a list in a field. Maps, `any` and `json.RawMessage` panic,
  because vendors can't promise their shape.
- **Vendors.** The model has to support structured output. Gemini combines it with tools from Gemini 3
  on. `bedrock.Chat` and MiniMax can't combine it with tools, so there `PromptAs` returns an error; for
  Claude on Bedrock use `bedrock.AnthropicChat`.
- **Caching.** On Claude, changing the schema between requests, or going from `Prompt` to `PromptAs`,
  starts the prompt cache over.

## Reasoning

`Thinking` in a definition (`Options.ThinkingLevel`) says how much the model reasons before it answers: `ThinkingMinimal`, `ThinkingLow`,
`ThinkingMedium` or `ThinkingHigh`. It is sent the way the model's vendor wants it:

| goai package | Sent |
|---|---|
| `anthropic`, and Claude on `azure`, `bedrock` and `vertex` | adaptive thinking and an effort; a token budget before Claude 4.6 |
| `google` | a thinking level; a token budget for Gemini 2.5 |
| `openai`, `azure`, `xai`, `openrouter`, `groq` and others with OpenAI's API, Gemini on `vertex` | `reasoning_effort` |
| `ollama` | `think` |

- Minimal is sent as low, because few models have a level below it.
- Nothing is sent to Claude, Gemini and GPT models known not to reason, to vendors not in the table, or to
  a model wrapped in a type of your own. Any other model that doesn't take the level answers with an error.
- `ThinkingOff`, or no level, sends nothing. Models that reason by default still do.
- Reasoning options of your own in `StreamOptions.ProviderOptions` replace all of this.
- Claude 5.1 and later reject their earlier thinking once the system prompt, the tools or an earlier message
  changed. So with adaptive thinking they are always sent `block_binding`, which leaves that thinking out. To
  get the error instead, set `"blockBinding": map[string]any{"prefixMismatchBehavior": "error"}` in your own
  `"thinking"` options. `bedrock.Chat` can't send it: use `bedrock.AnthropicChat` for Claude.

To decide yourself what a level means, set `ThinkingOptions`:

```go
minyan.Define(model).With(func(o *minyan.Options) {
    o.Loop.StreamOptions.ThinkingOptions = func(l minyan.ThinkingLevel) map[string]any {
        return map[string]any{"reasoning_effort": string(l), "reasoning_summary": "auto"}
    }
})
```

## Images and files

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
and files a tool returns. Without it, the model is told there is one it cannot see.
