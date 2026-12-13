# llmtrace for Laravel Go

Records the LLM calls and agent steps of a [Laravel Go](https://laravel.com/go) application in your own MongoDB, with their tokens, cost, timing and errors.

It writes the same documents as the [Python SDK](../python), so both can share a collection and the same trace pages.

Needs Go 1.27 or later, Laravel Go 0.3 and a MongoDB server. Laravel Go is still in beta, so check the tests before you move to a newer version of it.

## Try it

You need Go, `make` and a local MongoDB:

```shell
sudo systemctl start mongod
make demo
```

On Windows these live in Ubuntu (WSL). From PowerShell, in this folder:

```powershell
wsl -d Ubuntu-24.04 -u root -- bash -lc "systemctl start mongod && make demo"
```

This runs a small support agent in [`examples/demo`](examples/demo) and prints the trace it stored:

```text
STEP                         TYPE       TIME    INPUT   CACHED   OUTPUT  COST
answer                       agent     325ms
├─ chat gpt-6.2-sol          llm       152ms      416     1024       18  $0.0011144
├─ find_order                tool       21ms
└─ chat gpt-6.2-sol          llm       152ms      456     1024       24  $0.0012544
```

The model is a stand-in, so it needs no API key and costs nothing. `make serve` shows the same in a browser. `make demo-live` asks a real model on OpenRouter, with the key from the repository's `.env`.

## Set it up

1. Add the module. Until it has a release, point your application's `go.mod` at your copy of this folder:

   ```shell
   go mod edit -require github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go@v0.0.0
   go mod edit -replace github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go=../agent_observability_sdk/sdk/laravel-go
   ```

2. List the package in `bootstrap/app.go`:

   ```go
   import llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"

   Packages: []laravel.Package{llmtrace.New()},
   ```

3. Set the connection string in `.env`. Tracing is off without it.

   ```ini
   LLMTRACE_MONGO_URL=mongodb://127.0.0.1:27017
   LLMTRACE_PROJECT=support
   ```

4. Run `go mod tidy`, then create the indexes once per database:

   ```shell
   laravel llmtrace:migrate
   ```

   Add `--ttl-days=90` to have MongoDB delete older spans. That covers every span in the collection, including the Python SDK's.

## Record LLM calls

Give the middleware to your client. It works the same for `openai-go` and `anthropic-sdk-go`:

```go
client := openai.NewClient(option.WithMiddleware(llmtrace.Middleware))
```

Then pass the request to each call, or the `ctx` of a job or command. A call with `context.Background()` still works, but isn't recorded.

```go
completion, err := client.Chat.Completions.New(r, params)
```

Chat completions, the Responses API and Anthropic messages are recorded, whole or streamed. So are OpenRouter, Azure and other services with OpenAI's API.

For a stream, ask OpenAI to send the token counts, or the cost is unknown:

```go
params.StreamOptions = openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)}
```

## Group the steps of an agent

```go
func Answer(ctx context.Context, question string) (string, error) {
	return llmtrace.Trace(ctx, "answer", llmtrace.TypeAgent,
		func(ctx context.Context, span *llmtrace.Span) (string, error) {
			docs, err := search(ctx, question) // its spans become children of this one
			if err != nil {
				return "", err
			}
			return reply(ctx, question, docs)
		})
}
```

Inside the function, use the `ctx` it receives. That is how spans find their parent, also across goroutines and queued jobs.

For work that doesn't fit in one function, use `Start` and `End`:

```go
ctx, span := llmtrace.Start(ctx, "import", llmtrace.TypeSpan)
defer func() { span.End(err) }()
```

## Say whom it was for

```go
ctx := llmtrace.With(r, llmtrace.Details{
	UserID:    "u_4821",
	SessionID: "chat_17",
	Tags:      []string{"beta"},
	Metadata:  map[string]any{"plan": "pro"},
})
```

## Other providers

Record the model and tokens yourself, and the call is priced like the others:

```go
ctx, span := llmtrace.Start(ctx, "generate", llmtrace.TypeLLM)
span.SetModel("gemini-3.7-flash", "google")
span.SetProviderUsage(llmtrace.UsageGemini, response.UsageMetadata)
span.End(err)
```

## What is stored

Prompts, replies and error messages are **not** stored unless you set `LLMTRACE_CAPTURE_CONTENT=true`. To remove personal data from them first, set a mask:

```go
llmtrace.New(func(cfg *llmtrace.Config) {
	cfg.Mask = func(value any) any { return redactEmails(value) }
})
```

These are always stored, and never masked: user and session ids, tags, metadata, attributes, model settings and token counts. What you pass to `SetInput` and `SetOutput` is always stored too, but it is masked.

## Settings

| Variable | Default | What it does |
|---|---|---|
| `LLMTRACE_MONGO_URL` | | MongoDB connection string. Tracing is off without it |
| `LLMTRACE_DATABASE` | `llmtrace` | Database |
| `LLMTRACE_COLLECTION` | `llm_spans` | Collection |
| `LLMTRACE_PROJECT` | `default` | Keeps applications that share a collection apart |
| `LLMTRACE_CAPTURE_CONTENT` | `false` | Stores prompts, replies and error messages |
| `LLMTRACE_PRICES_FILE` | | Your prices, or LiteLLM's `model_prices_and_context_window.json` |
| `LLMTRACE_ENVIRONMENT` | `APP_ENV` | Stored with every span |
| `LLMTRACE_RELEASE` | | Stored with every span |
| `LLMTRACE_MAX_FIELD_CHARS` | `20000` | Longer inputs and outputs are cut short |

**Set your own prices.** The bundled table is a sample with one model. A model without a price is stored as `unpriced`, never guessed. A cost that the provider reports, as OpenRouter does, always wins.

Batch size, queue size and retries are fields of `llmtrace.Config`.

## When MongoDB is slow or down

Your application isn't affected. Spans wait in memory, up to 10,000 of them, and are written in the background. A failed batch is tried 4 times. After that it is dropped, with a warning in the log.

Servers and queue workers write what is left when they stop, which delays the stop by 5 seconds at most. Commands do the same before they exit, for up to `SERVER_SHUTDOWN_TIMEOUT` (20 seconds). `llmtrace.From(ctx).Stats()` counts what was written and what was dropped.

## Good to know

- When an SDK retries a request, each attempt is a span of its own, with a `retry_count`. The Python SDK records one span per call.
- Always read a stream to its end or close it. Otherwise its span only ends with the request, and is marked as `Canceled`.
- WebSocket and realtime connections aren't recorded.

## Work on this SDK

`make` lists the commands. Run `make check` before you push: it is what CI runs. The tests use a real MongoDB, and databases of their own that they delete.

Applications import only the top folder. Go doesn't let them import what is in `internal/`, so you may change that freely.

| Where | What it does |
|---|---|
| `llmtrace.go`, `config.go` | Installs the package: settings, the migrate command, the flush at shutdown |
| `span.go`, `scope.go` | `Trace`, `Start`, `With`, and how spans find their parent |
| `middleware.go` | Records the calls of an OpenAI or Anthropic client |
| `cost.go` | The public names for prices and token counts |
| `internal/provider` | Reads the requests and replies of OpenAI and Anthropic. Add another API here |
| `internal/record` | What a span keeps, and how it becomes a MongoDB document: masking, cutting short, errors, ids |
| `internal/cost` | Token counts and prices |
| `internal/export` | The queue, batches, retries, and the pause when MongoDB is down |
| `internal/mongostore` | Writes to MongoDB, and creates the indexes (`llmtrace:migrate`) |
| `internal/jsonvalue` | Copies values so that the application can keep changing them |
| `internal/spantest`, `internal/hook` | Helpers for the tests |
| `tests` | Tests that use the SDK the way an application does. The tests of one internal package are beside it |
| `examples/demo` | A Laravel Go application that uses the SDK |

A span goes through them in this order: `span.go` or `middleware.go`, then `internal/export`, `internal/record`, and `internal/mongostore`.
