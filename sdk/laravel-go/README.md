# llmtrace for Laravel Go

[![tests](https://github.com/Mesa-School/agent_observability_sdk/actions/workflows/tests.yml/badge.svg)](https://github.com/Mesa-School/agent_observability_sdk/actions/workflows/tests.yml)
![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)
![Laravel Go 0.3](https://img.shields.io/badge/Laravel_Go-0.3_beta-FF2D20?logo=laravel&logoColor=white)
![MongoDB](https://img.shields.io/badge/MongoDB-only_store-00684A?logo=mongodb&logoColor=white)

Records the LLM calls and agent steps of a [Laravel Go](https://laravel.com/go) application in your own MongoDB, with their tokens, cost, timing and errors.

```mermaid
flowchart LR
    subgraph app["Your Laravel Go application"]
        agent["Route, job or command<br/>runs your agent<br/><b>llmtrace.Trace</b>"] --> client["LLM client<br/><b>llmtrace.Middleware</b>"]
        agent -. "finished step" .-> queue[("Queue<br/>in memory")]
        client -. "finished call" .-> queue
    end
    client <--> llm["OpenAI, Anthropic,<br/>OpenRouter"]
    queue -- "background<br/>batches" --> mongo[("Your<br/>MongoDB")]
    mongo --> view["make logs, mongosh,<br/>Compass, trace viewer"]

    classDef laravel fill:#C2261B,stroke:#C2261B,color:#fff
    classDef go fill:#00708C,stroke:#00708C,color:#fff
    classDef db fill:#00684A,stroke:#00684A,color:#fff
    class agent laravel
    class client,queue go
    class mongo db
```

Your code never waits for tracing: each finished step, called a *span*, goes into a queue in memory, and a background goroutine writes it.

It stores the same documents as the [Python SDK](../python), so both can share a collection and the same trace pages. Laravel Go is still in beta, so run the tests before you move to a newer version of it.

**On this page:** [Try it](#try-it) · [See the traces](#see-the-traces-in-mongodb) · [Add it to your application](#add-it-to-your-application) · [How it works](#how-it-works) · [Settings](#settings) · [Work on this SDK](#work-on-this-sdk)

## Try it

The demo is a small support agent in [`examples/demo`](examples/demo). Its model is a stand-in, so it needs no API key and costs nothing.

You need [Go](https://go.dev/doc/install) 1.27 or later, `make`, and [MongoDB](https://www.mongodb.com/docs/manual/tutorial/install-mongodb-on-ubuntu/) with `mongosh`. On Windows, install them in Ubuntu ([WSL](https://learn.microsoft.com/windows/wsl/install)).

**1. Windows only: open Ubuntu from PowerShell,** in this folder. Keep the window open. When it closes, Ubuntu stops, and MongoDB with it.

```powershell
cd sdk\laravel-go
wsl -d Ubuntu-24.04 -u root -e bash -l
```

**2. Start MongoDB and run the demo.** Add `sudo` before `systemctl` if you aren't root.

```shell
systemctl start mongod
make demo
```

It prints the trace it just stored:

```text
Question: Where is my order 4821?
Answer:   I checked. Here is what I found: order 4821: on its way, arrives on Friday.

STEP                         TYPE       TIME    INPUT   CACHED   OUTPUT  COST
answer                       agent     325ms
├─ chat gpt-6.2-sol          llm       152ms      416     1024       18  $0.0011144
├─ find_order                tool       21ms
└─ chat gpt-6.2-sol          llm       152ms      456     1024       24  $0.0012544
```

**3. Try the rest:**

| Command | What it does |
|---|---|
| `make logs` | Shows the last 20 spans in MongoDB |
| `make serve` | Runs the demo in a browser: <http://localhost:8000/?q=Where+is+order+99>. Stop it with `Ctrl+C` |
| `make check` | Runs everything CI checks, including all tests |
| `make bench` | Measures the time that recording adds |
| `make demo-live` | Asks a real model on OpenRouter, with the key from the repository's `.env`. This costs a little |

From PowerShell you can also run one command without opening Ubuntu first:

```powershell
wsl -d Ubuntu-24.04 -u root -- bash -lc "systemctl start mongod && make demo && make logs"
```

## See the traces in MongoDB

Every step is one document in the collection `llm_spans` of the database `llmtrace`.

**In the terminal,** `make logs` shows the newest steps. To ask your own questions, open `mongosh llmtrace`:

```js
// The newest step, with everything that is stored
db.llm_spans.find().sort({ start_time: -1 }).limit(1)

// All steps of one trace, in order
db.llm_spans.find({ trace_id: "PASTE-A-TRACE-ID" }).sort({ start_time: 1, _id: 1 })

// What failed
db.llm_spans.find({ status: "error" }).sort({ start_time: -1 })

// Calls and cost per model
db.llm_spans.aggregate([
  { $match: { type: "llm" } },
  { $group: { _id: "$model", calls: { $sum: 1 }, cost: { $sum: "$cost_usd" } } }
])
```

**In a window,** connect [MongoDB Compass](https://www.mongodb.com/products/tools/compass) to `mongodb://localhost:27017` and open `llmtrace`, then `llm_spans`. On Windows, keep the Ubuntu window from step 1 open.

**As a timeline,** use the trace viewer of the [demo chatbot](../../examples/chatbot). It needs a one-time [setup](../../docs/usage-guide.md#1-set-up). Then, in a second PowerShell window:

```powershell
cd examples\chatbot
$env:MONGO_CONNECTION_STRING = "mongodb://localhost:27017"
$env:MONGO_DATABASE = "llmtrace"
$env:LLMTRACE_PROJECT = "demo"
.\.venv\Scripts\python.exe -m streamlit run app.py
```

Open **Traces** and choose **Everyone**:

![One question to the Laravel Go demo: the agent, two LLM calls and a tool call on a timeline, with their tokens and cost](../../docs/images/laravel-go-trace.png)

## Add it to your application

Four places change:

```text
your-app/
├── go.mod               1. the module
├── .env                 2. LLMTRACE_MONGO_URL
├── bootstrap/app.go     3. llmtrace.New() in Packages
└── your LLM client      4. llmtrace.Middleware, wherever you create the client
```

1. Add the module. Until it has a release, point your application's `go.mod` at your copy of this folder:

   ```shell
   go mod edit -require github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go@v0.0.0
   go mod edit -replace github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go=../agent_observability_sdk/sdk/laravel-go
   ```

2. Set the connection string in `.env`. Tracing is off without it.

   ```ini
   LLMTRACE_MONGO_URL=mongodb://127.0.0.1:27017
   LLMTRACE_PROJECT=support
   ```

3. List the package in `bootstrap/app.go`:

   ```go
   import llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"

   Packages: []laravel.Package{llmtrace.New()},
   ```

4. Give the middleware to your LLM client. It works the same for `openai-go` and `anthropic-sdk-go`:

   ```go
   client := openai.NewClient(option.WithMiddleware(llmtrace.Middleware))
   ```

5. Run `go mod tidy`, then create the indexes once per database:

   ```shell
   laravel llmtrace:migrate
   ```

   Add `--ttl-days=90` to have MongoDB delete older spans. That covers every span in the collection, including the Python SDK's.

### Record LLM calls

Pass the request to each call, or the `ctx` of a job or command. A call with `context.Background()` still works, but isn't recorded.

```go
completion, err := client.Chat.Completions.New(r, params)
```

Chat completions, the Responses API and Anthropic messages are recorded, whole or streamed. So are OpenRouter, Azure and other services with OpenAI's API.

For a stream, ask OpenAI to send the token counts, or the cost is unknown:

```go
params.StreamOptions = openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)}
```

### Group the steps of an agent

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

### Say whom it was for

```go
ctx := llmtrace.With(r, llmtrace.Details{
	UserID:    "u_4821",
	SessionID: "chat_17",
	Tags:      []string{"beta"},
	Metadata:  map[string]any{"plan": "pro"},
})
```

### Other providers

Record the model and tokens yourself, and the call is priced like the others:

```go
ctx, span := llmtrace.Start(ctx, "generate", llmtrace.TypeLLM)
span.SetModel("gemini-3.7-flash", "google")
span.SetProviderUsage(llmtrace.UsageGemini, response.UsageMetadata)
span.End(err)
```

## How it works

### One question, from the browser to MongoDB

The spans are written in the background, so the answer doesn't wait for them. (Only the demo waits, because it prints the trace.)

```mermaid
sequenceDiagram
    autonumber
    actor User as Browser
    participant Agent as Route and agent<br/>llmtrace.Trace
    participant MW as LLM client<br/>llmtrace.Middleware
    participant LLM as LLM provider
    participant Queue as Queue in memory
    participant DB as MongoDB

    User->>Agent: Where is my order 4821?
    Agent->>MW: What should I do?
    MW->>LLM: the same request
    LLM-->>MW: Call find_order
    MW-->>Agent: the same reply
    MW-)Queue: span "chat"
    Note over Agent: runs find_order
    Agent-)Queue: span "find_order"
    Agent->>MW: Here is the order
    MW->>LLM: the same request
    LLM-->>MW: It arrives on Friday
    MW-->>Agent: the same reply
    MW-)Queue: span "chat"
    Agent-)Queue: span "answer"
    Agent-->>User: It arrives on Friday
    Queue-)DB: all 4 spans in one write, about a second later
```

### What a span looks like

The four spans of that question share a `trace_id`, and `parent_span_id` makes them a tree. This is the second LLM call, shortened:

```js
{
  _id: "01a26f75-ba15-756b-a3e1-6ab348d1f3f7",             // the span's own id
  trace_id: "01a26f75-b95d-7411-911b-d7687c72b4ca",        // the same for all 4 spans
  parent_span_id: "01a26f75-b95d-7411-911b-d7687c72b4ca",  // the "answer" step
  project_id: "demo", type: "llm", name: "chat gpt-6.2-sol", status: "ok",
  start_time: ISODate("2026-12-13T12:51:56.053Z"),
  end_time: ISODate("2026-12-13T12:51:56.204Z"),
  model: "gpt-6.2-sol",
  input_tokens: 456, cache_read_tokens: 1024, output_tokens: 24,
  cost_usd: Decimal128("0.0012544"),
  cost_source: "computed",                                 // or "reported", "unpriced", "no_usage"
  user_id: "u_1", session_id: "demo", tags: ["demo"],
  attributes: { environment: "local", finish_reason: "stop" }
}
```

Prompts, replies and error messages are **not** stored unless you set `LLMTRACE_CAPTURE_CONTENT=true`. The demo does. To remove personal data from them first, set a mask:

```go
llmtrace.New(func(cfg *llmtrace.Config) {
	cfg.Mask = func(value any) any { return redactEmails(value) }
})
```

These are always stored, and never masked: user and session ids, tags, metadata, attributes, model settings and token counts. What you pass to `SetInput` and `SetOutput` is always stored too, but it is masked.

### When MongoDB is slow or down

Your application isn't affected. In the worst case, spans are lost, and you can see how many.

```mermaid
flowchart LR
    span["A span ends"] --> full{"10,000 spans<br/>waiting?"}
    full -- "no" --> queue[("Queue<br/>in memory")]
    queue -- "each second, or<br/>at 256 spans" --> write{"Write the batch,<br/>up to 4 tries"}
    write -- "stored" --> ok[("MongoDB")]
    write -- "all 4 failed" --> drop["Dropped<br/>and counted"]
    full -- "yes" --> drop

    classDef go fill:#00708C,stroke:#00708C,color:#fff
    classDef db fill:#00684A,stroke:#00684A,color:#fff
    classDef bad fill:#C2261B,stroke:#C2261B,color:#fff
    class span,queue go
    class ok db
    class drop bad
```

After 5 failed batches in a row, the SDK stops trying for 30 seconds, and drops what is due in that time. `llmtrace.From(ctx).Stats()` counts what was written and what was dropped, and failed batches also leave a warning in the log.

Servers and queue workers write what is left when they stop, which delays the stop by 5 seconds at most. Commands do the same before they exit, for up to `SERVER_SHUTDOWN_TIMEOUT` (20 seconds).

### Good to know

- When an SDK retries a request, each attempt is a span of its own, with a `retry_count`. The Python SDK records one span per call.
- Always read a stream to its end or close it. Otherwise its span only ends with the request, and is marked as `Canceled`.
- WebSocket and realtime connections aren't recorded.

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

## Work on this SDK

`make` lists the commands. Run `make check` before you push: it is what CI runs. The tests use a real MongoDB, and databases of their own that they delete.

Applications import only the top folder. Go doesn't let them import what is in `internal/`, so you may change that freely. A span takes this path through the code. Blue is the top folder:

```mermaid
flowchart LR
    mw["middleware.go<br/>LLM calls"] --> export["internal/export<br/>queue, batches, retries"]
    sp["span.go, scope.go<br/>agent steps"] --> export
    provider["internal/provider<br/>reads requests, replies"] --> mw
    export --> record["internal/record<br/>builds the document"]
    cost["internal/cost<br/>tokens and prices"] --> record
    record --> store["internal/mongostore<br/>writes"]
    store --> db[("MongoDB")]

    classDef go fill:#00708C,stroke:#00708C,color:#fff
    classDef db fill:#00684A,stroke:#00684A,color:#fff
    class mw,sp go
    class db db
```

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
| `examples/demo` | A Laravel Go application that uses the SDK, and the script behind `make logs` |
