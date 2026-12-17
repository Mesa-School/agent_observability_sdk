# Agent Observability SDK

[![tests](https://github.com/Mesa-School/agent_observability_sdk/actions/workflows/tests.yml/badge.svg)](https://github.com/Mesa-School/agent_observability_sdk/actions/workflows/tests.yml)

Tracing for LLM calls and AI agents that you host yourself. For every call it records:

- the request and the output
- token counts
- cost
- latency
- errors

It writes straight into a database you already run: PostgreSQL, MySQL or MongoDB. There's no
LangSmith or Langfuse and no tracing service to call. The app doesn't slow down, because the
database write happens on a background thread.

The Python package is **`llmtrace`** ([`sdk/python`](sdk/python)). There is also a version for
[Laravel Go](https://laravel.com/go) that writes to MongoDB ([`sdk/laravel-go`](sdk/laravel-go)).

```python
import llmtrace
from llmtrace.stores import MongoStore      # or PostgresStore / MySQLStore
from openai import OpenAI

llmtrace.init(store=MongoStore.from_url("mongodb+srv://..."), project="support-bot")
client = llmtrace.wrap(OpenAI())            # every call through this client is now traced

@llmtrace.trace(type="agent")
def answer(question):
    return client.chat.completions.create(model="...", messages=[...])
```

![Trace of one chat turn: the agent, two LLM calls and two tool calls on a timeline](docs/images/chatbot-traces.png)

## How it works

```mermaid
flowchart LR
    subgraph app["Your app process"]
        code["Agent code<br/>@llmtrace.trace"] --> wrap["Wrapped LLM client<br/>llmtrace.wrap(client)"]
        wrap -->|"span ends: ~10-25 µs"| queue[("In-memory queue<br/>bounded")]
        queue --> worker["Background exporter thread<br/>mask · truncate · price · batch"]
    end
    wrap <-->|"request / response<br/>never waits for tracing"| llm["LLM provider<br/>OpenAI · Anthropic · OpenRouter"]
    worker -->|"batched, idempotent writes"| db[("Your database<br/>PostgreSQL · MySQL · MongoDB")]
    db --> view["Grafana dashboard<br/>Streamlit trace viewer<br/>plain SQL / Mongo queries"]
```

1. **Wrap** your OpenAI or Anthropic client, and decorate your agent and tool functions.
   Each call becomes a *span*. Spans from one run share a `trace_id` and link to their parent.
2. When a span ends, it is **appended to an in-memory queue**. That's the only work on the
   request path: a median of 11–25 µs, measured on a laptop.
3. A **background thread** batches the queued spans every second or every 256 spans. It
   redacts and truncates content, works out the cost, and writes the batch in one insert.
   Writes are keyed on the span ID, so a retried batch never creates duplicates.
4. **Failures never reach your app.** A failed write is retried with backoff, a circuit breaker
   pauses writing while the database is down, and spans are dropped and counted when the queue is full.

Each user turn becomes a tree like this (real numbers from the demo chatbot):

```
chat_turn (agent)                     10.3 s   $0.00284
├── chat google/gemini-3.7-flash       7.3 s   $0.00129   decides to call two tools
├── search_docs (tool)                 1 ms
├── calculator (tool)                  0 ms
└── chat google/gemini-3.7-flash       3.0 s   $0.00155   writes the answer
```

More detail, including the failure handling and the path to a queue-based setup at scale,
is in [docs/architecture.md](docs/architecture.md).

## What's in this repo

```
.
├── sdk/python/                 The llmtrace SDK (pip package)
│   ├── src/llmtrace/
│   │   ├── __init__.py         init(), wrap(), trace, span, context, flush(), shutdown()
│   │   ├── tracing.py          spans, nesting, the @trace decorator
│   │   ├── exporter.py         background thread: queue, batching, retries, circuit breaker
│   │   ├── prepare.py          raw span → row: mask, truncate, normalise usage, price
│   │   ├── cost/               price table (prices.json) and usage normalisation
│   │   ├── stores/             PostgreSQL, MySQL, MongoDB, JSONL and in-memory adapters
│   │   ├── wrappers/           OpenAI (and OpenRouter, Azure) and Anthropic clients
│   │   └── cli.py              python -m llmtrace ddl | migrate
│   ├── tests/                  unit + integration tests
│   ├── examples/               quickstart, offline demo (no API keys)
│   └── benchmarks/             request-path overhead benchmark
├── sdk/laravel-go/             The SDK for Laravel Go, MongoDB only (Go module)
│   ├── *.go                    what applications use: New, Middleware, Trace, With
│   ├── internal/               queue, cost, provider formats, MongoDB
│   ├── tests/                  tests that use it the way an application does
│   ├── examples/chatbot/       the chatbot in Laravel Go: Dashboard, Chat, Traces, Costs and Load test pages
│   └── examples/loadtest/      a simulated model and a load generator, for make sim and make load
├── examples/chatbot/           Demo app: chat with a tool-using agent on OpenRouter, traced into
│                               MongoDB, with Traces and Costs pages (Streamlit, no Docker)
├── infra/stage1/               Docker Compose: PostgreSQL + a provisioned Grafana dashboard
├── infra/aws-loadtest/         Load test of the Laravel Go SDK on AWS: CloudFormation and scripts
├── docs/                       Usage guide, architecture, research report and notes, the visual plan
├── .env.example                Settings for the demo app (copy to .env, which git ignores)
└── .github/workflows/          CI: tests against real PostgreSQL, MySQL and MongoDB
```

## Quick start

New here? The **[usage guide](docs/usage-guide.md)** walks through setup, testing, the chatbot,
watching traces arrive live and PostgreSQL, step by step, with fixes for common errors.

### 1. Use the SDK in your app

The package is not on PyPI yet. Install it from this repo (you need read access):

```bash
pip install "llmtrace[mongo] @ git+https://github.com/Mesa-School/agent_observability_sdk.git#subdirectory=sdk/python"
# extras: [postgres]  [mysql]  [mongo]  - the core itself has no dependencies
```

The full guide covers what gets recorded, privacy, cost, the stores and running in production:
**[sdk/python/README.md](sdk/python/README.md)**.

### 2. Try the demo chatbot (no Docker)

You need Python 3.10+, a MongoDB connection string (Atlas works) and an OpenRouter API key.

```bash
cp .env.example .env                       # then fill in the MongoDB and OpenRouter values
cd examples/chatbot
python -m venv .venv
.venv/Scripts/python -m pip install -r requirements.txt     # macOS/Linux: .venv/bin/python
.venv/Scripts/python -m streamlit run app.py
```

Open http://localhost:8501, ask the agent something, then click **Trace →** under the answer.
There is a terminal version too: `python cli.py "what is 18% of 2450?"`.
See [examples/chatbot/README.md](examples/chatbot/README.md).

| Chat | Costs |
|---|---|
| ![Chat page](docs/images/chatbot-chat.png) | ![Costs page](docs/images/chatbot-costs.png) |

### 3. Or try the Laravel Go SDK

You need Go 1.27+, `make` and a MongoDB, local or on Atlas. On Windows, use Ubuntu in WSL.

```bash
cd sdk/laravel-go
make chat      # chat with a traced agent on http://localhost:8000
make logs      # the last questions: input, output, and the time of each step
make sim       # the chatbot with a simulated model, for load tests
make load      # in a second window: thousands of questions a second, watched on its Load test page
```

It uses the OpenRouter key and the MongoDB from `.env`, like the Python chatbot. Without a key, a stand-in answers for free.

| Chat | Traces |
|---|---|
| ![Laravel Go chat page](docs/images/laravel-go-chat.png) | ![Laravel Go traces page](docs/images/laravel-go-trace.png) |

[sdk/laravel-go/README.md](sdk/laravel-go/README.md) has the PowerShell commands, diagrams of how it works, how
to add it to your application, and what a load test on a laptop showed. To run the load test on AWS, see
[infra/aws-loadtest](infra/aws-loadtest).

### 4. Or run PostgreSQL + Grafana (Docker)

```bash
cd infra/stage1 && cp .env.example .env && docker compose up -d
```

See [infra/stage1/README.md](infra/stage1/README.md).

## Features

| | |
|---|---|
| **Providers** | OpenAI (Chat Completions and Responses), Anthropic Messages, and any OpenAI-compatible API (OpenRouter, Azure, vLLM). Sync, async and streaming. Any other provider via `span.set_model()` / `span.set_usage()`. |
| **Agents** | `@llmtrace.trace` and `with llmtrace.span(...)` for agent steps, tools and retrieval. Nested spans form the trace tree, also across `asyncio.gather`. User, session, tags and metadata via `llmtrace.context(...)`. |
| **Cost** | Uses the provider's reported cost when there is one, including OpenRouter BYOK. Otherwise a dated price table with cache reads and writes, reasoning tokens, long-context tiers and batch/flex tiers. Every row records how its cost was found. |
| **Storage** | PostgreSQL, MySQL, MongoDB, JSON Lines, or your own `write_spans()`. The table definition comes from `python -m llmtrace ddl postgres`. |
| **Privacy** | Prompts, outputs and error messages are **not** stored unless you set `capture_content=True`. Errors are still recorded by type, HTTP status and error code. A `mask` function redacts content before it leaves the process. Long fields are truncated. |
| **Safety** | The request path never blocks and never raises. Memory use is bounded. Forking servers (gunicorn, uWSGI, Celery) get fresh connections in each child. `flush()` is there for serverless. |

## Development

```bash
cd sdk/python
python -m venv venv && venv/Scripts/python -m pip install -e ".[dev,postgres,mysql,mongo]"
venv/Scripts/python -m pytest                      # database tests skip unless you point them at a database:
# LLMTRACE_TEST_PG_DSN=postgresql://...  LLMTRACE_TEST_MYSQL_URL=mysql://...  LLMTRACE_TEST_MONGO_URL=mongodb://...

cd ../../examples/chatbot && .venv/Scripts/python -m pytest     # chatbot tests (no network, no API key)

cd ../../sdk/laravel-go && make check              # Laravel Go SDK: everything CI checks, needs MongoDB
```

CI ([.github/workflows/tests.yml](.github/workflows/tests.yml)) runs the SDK tests on Python
3.10–3.13 against real PostgreSQL, MySQL and MongoDB containers, the Laravel Go SDK's tests against
MongoDB, plus the chatbot tests.

## Status

Stage 1 of the plan is built: the Python SDK, the database adapters, the cost engine, the demo
chatbot and the Postgres + Grafana stack. The Laravel Go SDK is new.

| Checked | How |
|---|---|
| SDK core, wrappers, cost engine | unit tests, using the real OpenAI/Anthropic client libraries against mocked HTTP |
| Laravel Go SDK | unit tests with the real OpenAI/Anthropic client libraries against a local stand-in, and a real MongoDB. Its chatbot also end to end against OpenRouter |
| PostgreSQL store and Grafana queries | against a real PostgreSQL wire server, locally |
| MongoDB store, demo chatbot | end to end against MongoDB Atlas and OpenRouter |
| MySQL store, Postgres `COPY` mode, Docker stack | in CI only: not yet run against a live server |

Next: syncing a real price list, a TypeScript SDK, a LangChain/LangGraph callback handler, and
stage 2 (Kafka/Redpanda with writer workers) once one database is no longer enough. See
[docs/architecture.md](docs/architecture.md#growing-stage-1--stage-2).
