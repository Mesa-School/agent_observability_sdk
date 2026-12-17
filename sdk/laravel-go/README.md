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

It stores the same documents as the [Python SDK](../python), plus `duration_ms` and `metadata`, so both can share a collection and the same trace pages. Laravel Go is still in beta, so run the tests before you move to a newer version of it.

**On this page:** [Try it](#try-it) · [See the traces](#see-the-traces-in-mongodb) · [Test it under load](#test-it-under-load) · [Add it to your application](#add-it-to-your-application) · [How it works](#how-it-works) · [Settings](#settings) · [Work on this SDK](#work-on-this-sdk)

## Try it

[`examples/chatbot`](examples/chatbot) is a web app with an agent that can use a calculator, a clock and a small docs search. Under each answer you see what the agent did, and its trace is one click away. A dashboard adds up all the questions.

![The chat page: three questions, and under each answer a timeline with the LLM calls, the tool, tokens, cost and time](../../docs/images/laravel-go-chat.png)

You need [Go](https://go.dev/doc/install) 1.27 or later, `make`, and [MongoDB](https://www.mongodb.com/docs/manual/tutorial/install-mongodb-on-ubuntu/), on your machine or on Atlas. On Windows, install them in Ubuntu ([WSL](https://learn.microsoft.com/windows/wsl/install)).

**1. Fill in the repository's `.env`** ([example](../../.env.example)). The Python chatbot uses the same file, and you can leave out either part:

- `OPENROUTER_API_KEY`: a real model answers, and each question costs a little. Without it, a stand-in answers for free. It uses the tools, but only repeats what they return.
- `MONGO_CONNECTION_STRING` and `MONGO_DATABASE`: the traces go there, for example to Atlas. Without them, they go to `llmtrace` in the MongoDB on your machine.

**2. Windows only: open Ubuntu from PowerShell,** in this folder. Keep the window open. When it closes, Ubuntu stops, and MongoDB with it.

```powershell
cd sdk\laravel-go
wsl -d Ubuntu-24.04 -u root -e bash -l
```

**3. Start MongoDB and the chatbot.** Skip the first line if your traces go to Atlas. Add `sudo` before `systemctl` if you aren't root.

```shell
systemctl start mongod
make chat
```

**4. Open <http://localhost:8000>,** choose **Chat**, and ask something. Stop the chatbot with `Ctrl+C`. If port 8000 is taken, use `make chat PORT=8001`.

| Page | What it shows |
|---|---|
| **Dashboard** | Questions, answer time and cost over the last hour to 30 days. Who asked, from which device, system, browser and country. The models, the tools, and what failed |
| **Chat** | The conversation. Click the line under an answer to open its trace |
| **Traces** | The steps of each question on a timeline. Open a step to see what went in and what came out |
| **Costs** | Spending per hour or day, per model and per user |
| **Load test** | During a [load test](#test-it-under-load): questions a minute, answer time, CPU, and spans written or dropped. Also each past test |

## See the traces in MongoDB

Every step is one document in the collection `llm_spans`, with its input, its output, `duration_ms` (the time it took) and `metadata` (the user's device, and more). The chatbot's sidebar shows which database and server they are in.

**In the browser,** the chatbot's **Traces** page reads them from there:

![The Traces page: one question with the agent, two LLM calls and a tool call on a timeline, with tokens and cost](../../docs/images/laravel-go-trace.png)

**In the terminal,** `make logs` shows the last 5 questions. While the chatbot runs, use a second PowerShell window in this folder:

```powershell
wsl -d Ubuntu-24.04 -u root -- bash -lc "make logs"
```

```text
2026-12-13 14:02:17 UTC  user demo-user  chat chat-988db724
From:   mobile, Pixel 7, Android 14, Chrome 148.0.7778.96, 127.0.0.1, Asia/Calcutta
Input:  What is 12 * 12?
Output: 12 * 12 is 144.
┌────────────────────────────────┬───────┬────────┬────────────────┬────────────┬───────────────────────────────────┐
│ Step                           ┆ Type  ┆ Time   ┆ Tokens         ┆ Cost       ┆ Details                           │
╞════════════════════════════════╪═══════╪════════╪════════════════╪════════════╪═══════════════════════════════════╡
│ chat_turn                      ┆ agent ┆ 3.23 s ┆ 431 in, 81 out ┆ $0.0012540 ┆                                   │
│ └ chat google/gemini-3.7-flash ┆ llm   ┆ 1.74 s ┆ 188 in, 53 out ┆ $0.0006795 ┆                                   │
│ └ calculator                   ┆ tool  ┆ 390 µs ┆                ┆            ┆ {"expression":"12 * 12"} gave 144 │
│ └ chat google/gemini-3.7-flash ┆ llm   ┆ 1.49 s ┆ 243 in, 28 out ┆ $0.0005745 ┆                                   │
└────────────────────────────────┴───────┴────────┴────────────────┴────────────┴───────────────────────────────────┘
```

**As documents,** open the collection in [MongoDB Compass](https://www.mongodb.com/products/tools/compass). Filter by `{ project_id: "laravel-chatbot" }`, because the Python chatbot can write to the same one. The MongoDB on your machine is at `mongodb://localhost:27017`. On Windows, keep the Ubuntu window from step 2 open for it.

The chatbot's pages and `make logs` only show its own project. For the traces of your application, use the viewer of the [Python chatbot](../../examples/chatbot). Point its `MONGO_CONNECTION_STRING` and `MONGO_DATABASE` at your database, and set `LLMTRACE_PROJECT` to your project.

## Test it under load

`make sim` runs the chatbot with a simulated model, and `make load` sends it questions at the rate you plan, as users on phones, tablets and laptops in many countries would. Neither needs an API key, and neither touches the MongoDB in `.env`: the spans go to the database `llmtrace_load` in the MongoDB on your machine.

**1. Start the chatbot,** in Ubuntu, in this folder:

```shell
systemctl start mongod
make sim
```

**2. Send questions,** from a second Ubuntu window, in this folder:

```shell
make load PLAN=1m:100,3m:500 NAME="First try"
```

Each stage of `PLAN` moves to a rate, in questions a second, over a time: `1m:100` rises to 100 a second over one minute, and `3m:500` then rises to 500 over three. Stop early with `Ctrl+C`.

**3. Watch it** on the **Load test** page, <http://localhost:8000/#load>. Every 5 seconds, each app server saves how many requests it answered and how fast, its CPU and memory, and how many spans the SDK wrote and dropped. The load generator saves what it sent. When the test ends, it prints a summary, and the run stays on the page.

### What a laptop managed

On one laptop with 14 cores, with the app, MongoDB, the simulated model and the load generator all on it:

| Plan | Questions | Best minute | Answer time p50, p95, p99 | App CPU, peak | Spans written | Spans dropped |
|---|---|---|---|---|---|---|
| `20s:50,40s:200` | 5,500 | 5,606 | 1.9 s, 3.0 s, 3.7 s | 5% | 22,014 | 0 |
| `30s:150,90s:600` | 36,000 | 26,596 | 1.9 s, 3.0 s, 3.7 s | 23% | 144,142 | 0 |
| `30s:200,2m:1500,2m:3000,1m:3000` | 537,744 | 176,534 | 2.3 s, 5.9 s, 15.3 s | 85% | 727,660 | 1,378,257 |

The simulated model alone takes about 1.9 seconds. Every question got its answer.

- **Up to about 1,000 questions a second,** 4,000 spans a second, the SDK wrote every span.
- **From about 1,100 a second,** MongoDB took no more than 3,500 to 4,800 spans a second. The SDK's queue of 10,000 spans filled, and it [dropped the rest](#when-mongodb-is-slow-or-down) rather than slow the answers down. MongoDB shared the laptop's CPU with everything else here. The test on AWS gives it a machine of its own.
- **At 3,000 a second,** the laptop's CPU reached 90 to 99%, and the slowest answers took 15 seconds.
- **The Dashboard reads every span of its period.** With 900,000 spans it takes about 10 seconds. The Load test page only reads the 5-second samples, and stays fast.

### On AWS

[`infra/aws-loadtest`](../../infra/aws-loadtest) runs the same test on three machines: the app with the SDK, MongoDB, and the load generator with the model. It costs about 0.57 USD an hour, until you delete it.

### On a public host

Set `CHATBOT_PASSWORD`, and every page and API call asks for it, with any user name; `/healthz` stays open for the load balancer. Behind a load balancer, `TRUSTED_PROXIES` names the networks whose `X-Forwarded-For` the chatbot believes, such as `10.0.0.0/16`, so that traces keep the visitor's address. To send it questions, give the load generator the password in its environment, never on its command line:

```shell
LOADGEN_PASSWORD='the password' bin/loadgen -target https://chatbot.example.org -plan 1m:20
```

With an `OPENROUTER_API_KEY`, every one of those questions goes to the real model and is paid for.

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

`Metadata` is stored in `attributes`, as the Python SDK does. The `metadata` block below is separate.

### Know the device

Each step of a web request, and of the jobs it queued, gets a `metadata` block. You don't have to do anything for it:

```js
metadata: {
  device:  { type: "mobile", model: "Pixel 7", os: "Android", os_version: "14", browser: "Chrome",
             browser_version: "148.0.7778.96", languages: ["en-IN", "en"], user_agent: "Mozilla/5.0 (Linux; …" },
  network: { ip: "103.21.4.0", country: "IN" },     // without the last part of the address
  request: { id: "7262c107…", method: "POST", route: "/api/chat", host: "app.test", https: true,
             protocol: "HTTP/2.0", referer: "www.app.test" },
  client:  { timezone: "Asia/Kolkata", screen: { width: 412, height: 915 } },   // what your app sends
  server:  { host: "web-1", os: "linux", arch: "amd64", go: "1.27.5", laravel: "v0.3.0", sdk: "v0.1.0" }
}
```

A browser's request doesn't tell the screen, the time zone, or Windows 10 from 11. Let your page or app send what you need, and pass it on:

```go
ctx := llmtrace.With(r, llmtrace.Details{Client: input.Client}) // a map[string]any
```

The chatbot does this: see `client` in [`app.js`](examples/chatbot/page/app.js).

- **This is personal data.** Tell your users about it. `LLMTRACE_COLLECT_METADATA=false` turns it off.
- **Never stored:** cookies, login tokens, the request's body, and the parameters and path of its address. Only the route's pattern is.
- **The IP address** loses its last part, unless you set `LLMTRACE_FULL_IP=true`. Behind a load balancer, list it in Laravel's `Middleware.Proxies`, or you get the balancer's address. The demo chatbot takes that list from `TRUSTED_PROXIES`, such as `10.0.0.0/16`.
- **`country`** is there when Cloudflare, CloudFront or Vercel is in front of your application.
- **Routes in `Routes.Bare`** have no `route`. Commands and scheduled work only have `server`.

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

The spans are written in the background, so the answer doesn't wait for them.

```mermaid
sequenceDiagram
    autonumber
    actor User as Browser
    participant Agent as Route and agent<br/>llmtrace.Trace
    participant MW as LLM client<br/>llmtrace.Middleware
    participant LLM as LLM provider
    participant Queue as Queue in memory
    participant DB as MongoDB

    User->>Agent: What is 18% of 2,450?
    Agent->>MW: What should I do?
    MW->>LLM: the same request
    LLM-->>MW: Call calculator
    MW-->>Agent: the same reply
    MW-)Queue: span "chat"
    Note over Agent: runs calculator
    Agent-)Queue: span "calculator"
    Agent->>MW: It returned 441
    MW->>LLM: the same request
    LLM-->>MW: 18% of 2,450 is 441
    MW-->>Agent: the same reply
    MW-)Queue: span "chat"
    Agent-)Queue: span "chat_turn"
    Agent-->>User: 18% of 2,450 is 441
    Queue-)DB: all 4 spans in one write, about a second later
```

### What a span looks like

The four spans of that question share a `trace_id`, and `parent_span_id` makes them a tree. This is the second LLM call, shortened:

```js
{
  _id: "01a26fac-6759-70c1-bda5-0f893ec01250",             // the span's own id
  trace_id: "01a26fac-5d2b-7525-b78f-6f91c8599e0a",        // the same for all 4 spans
  parent_span_id: "01a26fac-5d2b-7525-b78f-6f91c8599e0a",  // the "chat_turn" step
  project_id: "laravel-chatbot", type: "llm", name: "chat google/gemini-3.7-flash", status: "ok",
  start_time: ISODate("2026-12-13T13:51:39.353Z"),
  end_time: ISODate("2026-12-13T13:51:40.975Z"),
  duration_ms: 1622.02,                                    // to the microsecond
  provider: "openrouter", model: "google/gemini-3.7-flash",
  input_tokens: 269, cache_read_tokens: 0, output_tokens: 31, reasoning_tokens: 15,
  cost_usd: Decimal128("0.000636"),
  cost_source: "reported",                                 // or "computed", "unpriced", "no_usage"
  user_id: "demo-user", session_id: "chat-c6297dc2", tags: ["chatbot"],
  attributes: { environment: "local", finish_reason: "stop" }
}
```

Prompts, replies and error messages are **not** stored unless you set `LLMTRACE_CAPTURE_CONTENT=true`. The chatbot does. To remove personal data from them first, set a mask:

```go
llmtrace.New(func(cfg *llmtrace.Config) {
	cfg.Mask = func(value any) any { return redactEmails(value) }
})
```

These are always stored, and never masked: user and session ids, tags, [metadata](#know-the-device), attributes, model settings and token counts. What you pass to `SetInput` and `SetOutput` is always stored too, but it is masked.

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
| `LLMTRACE_COLLECT_METADATA` | `true` | Stores the device, network, request and server |
| `LLMTRACE_FULL_IP` | `false` | Stores the user's whole IP address |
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
| `metadata.go` | Notes who sent a request, for the `metadata` block |
| `cost.go` | The public names for prices and token counts |
| `internal/provider` | Reads the requests and replies of OpenAI and Anthropic. Add another API here |
| `internal/record` | What a span keeps, and how it becomes a MongoDB document: masking, cutting short, errors, ids |
| `internal/useragent` | Finds the device, system and browser in a `User-Agent` header |
| `internal/cost` | Token counts and prices |
| `internal/export` | The queue, batches, retries, and the pause when MongoDB is down |
| `internal/mongostore` | Writes to MongoDB, and creates the indexes (`llmtrace:migrate`) |
| `internal/jsonvalue` | Copies values so that the application can keep changing them |
| `internal/spantest`, `internal/hook` | Helpers for the tests |
| `tests` | Tests that use the SDK the way an application does. The tests of one internal package are beside it |
| `examples/chatbot` | The chatbot: a Laravel Go application that uses the SDK, with the command behind `make logs`, and the Dashboard and Load test pages |
| `examples/loadtest` | The simulated model and the load generator of `make sim` and `make load` |
