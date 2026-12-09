# Architecture

How `llmtrace` records LLM and agent activity without adding latency, and how the setup grows
from a single database to a queue-based pipeline. The research behind these choices is in
[research/design-report.md](research/design-report.md).

## The problem it solves

Hosted tracing tools (LangSmith, Langfuse) ship spans to their own service. Writing each span
straight to your own database on the request path would add a network round trip to every LLM
call. `llmtrace` does neither of these:
- Spans are buffered in memory.
- A background thread writes them in batches, directly to a database you already run.

## Components

```mermaid
flowchart TB
    subgraph process["Application process"]
        direction TB
        subgraph capture["Capture: request path"]
            deco["@llmtrace.trace<br/>llmtrace.span()"]
            wrapper["llmtrace.wrap(client)<br/>OpenAI · Anthropic · OpenAI-compatible"]
            ctx["llmtrace.context()<br/>user · session · tags"]
        end
        queue[("Bounded queue<br/>collections.deque")]
        subgraph export["Export: background thread"]
            prepare["prepare<br/>mask → truncate → usage → cost → row"]
            retry["retries · backoff<br/>circuit breaker"]
        end
        deco --> queue
        wrapper --> queue
        ctx -.-> deco
        queue --> prepare --> retry
    end
    retry --> stores
    subgraph stores["Store adapters: write_spans(rows)"]
        pg["PostgresStore<br/>INSERT … ON CONFLICT DO NOTHING"]
        my["MySQLStore<br/>INSERT IGNORE"]
        mo["MongoStore<br/>insert_many, _id = span_id"]
        jl["JsonlStore / your own"]
    end
```

| Piece | Code | Job |
|---|---|---|
| Spans and context | [`tracing.py`](../sdk/python/src/llmtrace/tracing.py) | Times each step. A `ContextVar` keeps the current trace, so children (including `asyncio` tasks) attach to the right parent. |
| Provider wrappers | [`wrappers/`](../sdk/python/src/llmtrace/wrappers) | Patch `create()` on one client instance. They capture model, parameters, usage and output. Streams pass through unchanged and record time to first token. |
| Exporter | [`exporter.py`](../sdk/python/src/llmtrace/exporter.py) | Bounded queue plus one daemon thread: batching, retries, circuit breaker, fork handling, `flush()`. |
| Prepare | [`prepare.py`](../sdk/python/src/llmtrace/prepare.py) | Turns a raw span into a row: masking, truncation, token normalisation and cost. |
| Cost | [`cost/`](../sdk/python/src/llmtrace/cost) | Normalises usage across providers, applies dated price tables, and handles reported cost (OpenRouter, including BYOK). |
| Stores | [`stores/`](../sdk/python/src/llmtrace/stores) | One small adapter per database, plus the shared SQL schema. |

## One LLM call, step by step

```mermaid
sequenceDiagram
    autonumber
    participant App as Your code
    participant SDK as llmtrace (in process)
    participant LLM as LLM provider
    participant Q as Queue
    participant W as Exporter thread
    participant DB as Database
    App->>SDK: client.chat.completions.create(...)
    SDK->>LLM: the same request, unchanged
    LLM-->>SDK: response
    SDK->>Q: append the finished span (~10-25 µs)
    SDK-->>App: the same response object
    Note over W: every 1 s, or as soon as 256 spans are queued
    W->>Q: take a batch
    W->>W: mask, truncate, normalise usage, price
    W->>DB: one batched insert (safe to repeat)
    alt database unavailable
        W->>W: retry with backoff, then pause 30 s (circuit breaker)
    end
```

Everything below step 5 happens after your code already has its answer.

## Data model

One row (or document) per span. Every store has the same fields:

| Field | Meaning |
|---|---|
| `project_id`, `trace_id`, `span_id`, `parent_span_id` | Identity and tree. IDs are time-ordered UUIDv7s. The key is `(project_id, span_id)`. |
| `type`, `name`, `status` | `agent` / `llm` / `tool` / anything you choose; `ok` or `error` |
| `error` | Exception type, plus the HTTP status and error code for API errors, for example `RateLimitError (status 429, code rate_limit_exceeded)`. The message is added only with `capture_content=True`, after masking. At most 2,000 characters. |
| `start_time`, `end_time`, `first_token_at` | Timing, in UTC |
| `provider`, `model` | e.g. `openrouter`, `google/gemini-3.7-flash`. OpenRouter's upstream provider goes in `attributes`. |
| `input_tokens`, `cache_read_tokens`, `cache_write_tokens`, `output_tokens`, `reasoning_tokens` | Usage, normalised across providers. `input_tokens` excludes cache reads. |
| `cost_usd`, `cost_source`, `price_table_version` | Cost, how it was found (`reported` / `computed` / `unpriced` / `no_usage`), and which price table was used |
| `user_id`, `session_id`, `tags`, `attributes` | From `llmtrace.context()`, plus parameters, finish reason, environment and release |
| `input`, `output` | Prompt and response: only with `capture_content=True`, after masking and truncation |
| `usage_raw` | The provider's usage block, as returned |

The SQL definition comes from `python -m llmtrace ddl postgres` (or `mysql`). MongoDB uses the same
field names, with `_id` = `span_id`.

## When things go wrong

| Situation | What happens | Your app sees |
|---|---|---|
| Queue full (database slow for a long time) | New spans are dropped and counted in `stats()["dropped_overflow"]` | nothing |
| Write fails | Retried with exponential backoff. After 5 failed batches in a row, writes pause for 30 s. | nothing |
| Process exits | `atexit` flushes what's queued, within a timeout | normal exit |
| Serverless function returns | Call `llmtrace.flush()` before returning | a short wait you choose |
| `fork()` (gunicorn, uWSGI, Celery) | The child gets a fresh queue and thread, and new DB connections. The parent's connections are left untouched. | nothing |
| One span contains a NUL character (Postgres) | The character is stripped, so the batch is still written | nothing |

## Growing: stage 1 → stage 2

```mermaid
flowchart LR
    subgraph s1["Stage 1: built"]
        a1["App + llmtrace"] --> d1[("PostgreSQL / MySQL / MongoDB")]
        d1 --> v1["Grafana · Streamlit viewer"]
    end
    subgraph s2["Stage 2: when one database is not enough"]
        a2["App + llmtrace<br/>same code"] --> k["Kafka / Redpanda"]
        k --> w["Writer workers<br/>same store adapters"]
        w --> d2[("PostgreSQL · MongoDB · ClickHouse")]
        w --> o[("S3 / MinIO<br/>large prompts and outputs")]
        d2 --> v2["Grafana · viewer"]
    end
    s1 -.->|"swap the store, keep the code"| s2
```

Stage 2 changes how spans travel, not how they are created:
- The app gets a store that produces spans to Kafka or Redpanda.
- Writer services consume those topics and call the same adapters, or a ClickHouse one, for analytics at volume.
- Large payloads go to object storage, with a reference kept in `input_ref` / `output_ref`.

Move to stage 2 when write volume or retention outgrows one database, or when several teams need
the same spans.

## Design decisions

- **A thread, not asyncio.** It works the same way in sync and async apps, in Flask, Django,
  FastAPI and Celery, and it never touches the app's event loop.
- **Drop rather than block.** Tracing must never become the reason the app is slow or down.
  Drops are counted, so they show up in monitoring.
- **Idempotent writes.** Retries are what make delivery reliable. Keying on `span_id` makes them safe.
- **Content off by default.** Prompts often hold personal data, so storing them is an explicit
  choice, and a mask runs first.
- **Dated prices.** A price change never rewrites past costs. Each row records which table priced it.
