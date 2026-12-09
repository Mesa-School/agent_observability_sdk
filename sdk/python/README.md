# llmtrace

Tracing for LLM calls and agents that writes to **your own database**: PostgreSQL, MySQL, MongoDB,
or a JSON Lines file. It records each request, its output, token usage and cost. No tracing
service sits in between, and the call you are tracing never waits for the database.

```
your code ── LLM call ──► provider
     │
     └─ span ends ─► in-memory queue ─► background thread ─► batch INSERT ─► your DB
        (~10–25 µs)                       (mask, truncate, price, every 1 s or 256 spans)
```

On the request path a finished span is appended to a queue, measured on a laptop at a median of 11–25 µs
and a p99 of 30–140 µs per span (`benchmarks/overhead_benchmark.py`, with a store that takes 50 ms
per batch). Pricing, masking and the database write happen on one background thread.
Spans are dropped when the queue is full or the database stays down, and both cases are counted.
The SDK never blocks the call and never raises into your code.

## Install

The package is not on PyPI yet. Install it from GitHub, choosing the extra for your database:

```bash
pip install "llmtrace[postgres] @ git+https://github.com/Mesa-School/agent_observability_sdk.git#subdirectory=sdk/python"
```

| Extra | Pulls in |
|---|---|
| `[postgres]` | psycopg 3 + psycopg_pool |
| `[mysql]` | PyMySQL (with `rsa`, needed for MySQL 8's default login method) |
| `[mongo]` | pymongo |
| none | nothing: JSONL and custom stores need no dependencies |

From a clone, use `pip install -e "sdk/python[postgres]"`. Python 3.10+. The core package uses only
the standard library.

## Quick start

```python
import llmtrace
from llmtrace.stores import PostgresStore
from openai import OpenAI

store = PostgresStore.from_dsn("postgresql://llmtrace:...@localhost:5433/llmtrace")
store.migrate()                                   # once; or `python -m llmtrace migrate postgres`
llmtrace.init(store=store, project="support-bot", environment="prod")

client = llmtrace.wrap(OpenAI())                  # or anthropic.Anthropic(), sync or async

@llmtrace.trace(type="tool")
def lookup_order(order_id): ...

@llmtrace.trace(type="agent")
def support_agent(question):
    order = lookup_order(4821)                    # child span
    return client.chat.completions.create(...)    # child span: model, tokens, cost, latency

with llmtrace.context(user_id="u_4821", session_id="s_77f0", tags=["beta"]):
    support_agent("Where is my order?")
```

Each call above becomes one row in `llm_spans`. All rows from one `support_agent` run share a
`trace_id`, and `parent_span_id` links them into a tree.

Try it without API keys: `python examples/offline_demo.py`. It writes to `llmtrace-demo.jsonl`, or to
PostgreSQL if `LLMTRACE_DSN` is set. The Postgres + Grafana stack to view the spans is in
[`../../infra/stage1`](../../infra/stage1).

## What is traced

| Source | How |
|---|---|
| OpenAI `chat.completions.create`, `responses.create` | `llmtrace.wrap(client)`. Covers streaming and async clients. |
| Anthropic `messages.create` | `llmtrace.wrap(client)`. Covers streaming, async, thinking and tool use. |
| Your functions | `@llmtrace.trace(type="agent" \| "tool" \| "span" ...)`, sync or async |
| Any block of code | `with llmtrace.span("rerank", type="retrieval") as s:` |
| Any other provider (Gemini, Bedrock, vLLM, plain HTTP) | a span plus `s.set_model(...)` and `s.set_usage(...)`, shown below |

```python
with llmtrace.span("generate", type="llm") as s:
    resp = my_llm(prompt)
    s.set_model("llama-4-70b", provider="vllm")
    s.set_usage({"input_tokens": 1200, "cache_read_tokens": 0, "output_tokens": 300})
    # provider-shaped usage works too: s.set_usage(resp.usage_metadata, kind="gemini")
```

**Streaming:** wrapped streams pass every chunk through unchanged. They record time to first token
and finish the span when the stream ends, is closed, or is dropped. OpenAI reports token usage for a
streamed *chat completion* only if you pass `stream_options={"include_usage": True}`. The SDK
does not add it for you, because the extra final chunk has no `choices` and that breaks code that
reads `chunk.choices[0]`. Responses API and Anthropic streams always include usage.

## Privacy: prompts and outputs

`capture_content=False` is the default, so prompts, outputs, function arguments and error messages
are **not stored**. Timing, model, tokens, cost and IDs are always stored, and so is the type of any
error. An error's message counts as content, because a provider error can repeat the prompt. By
default the `error` field holds only the exception type and, for API errors, the HTTP status and
error code, for example `RateLimitError (status 429, code rate_limit_exceeded)`. You can turn content
capture on, and you can redact before anything leaves the process:

```python
def mask(value):                 # runs on the background thread, on every input, output and error message
    return redact_emails(value)  # your function; if it raises, the field is stored as "[redacted: mask failed]"

llmtrace.init(store=store, capture_content=True, mask=mask, max_field_chars=20_000)
```

Fields longer than `max_field_chars` are stored as `{"_truncated": true, "chars": n, "preview": ...}`.
Calling `span.set_input()` or `set_output()` yourself always records the value.

## Cost

Cost comes from token usage multiplied by a **dated price table**, using the price in effect when the
call started. A future price change therefore never rewrites past costs. Cached-input reads, cache
writes (including the 5-minute and 1-hour TTLs), reasoning tokens, long-context tiers and service
tiers (`batch`, `flex`, ...) are each priced separately. Each row says how its cost was found, in
`cost_source`:

| `cost_source` | Meaning |
|---|---|
| `computed` | priced from the table; `price_table_version` records which table |
| `reported` | the provider returned a cost (e.g. OpenRouter's `usage.cost`), so that cost is used as-is |
| `unpriced` | the model is not in the table, so `cost_usd` is NULL |
| `no_usage` | the call returned no token counts, e.g. an OpenAI stream without `include_usage` |

> **Bring your own prices.** The bundled table holds one sample model only. Without your own
> prices, most calls will be `unpriced`. Load your providers' rate cards, or LiteLLM's
> `model_prices_and_context_window.json`:
>
> ```python
> llmtrace.init(store=store, price_table="prices.json")   # llmtrace format or LiteLLM format
> ```
>
> The Grafana dashboard has an **Unpriced models** panel that lists what is still missing.

The format, in USD per million tokens:

```json
{"version": "acme-2026-12", "models": [
  {"id": "gpt-6.2-sol", "effective_from": "2026-12-01",
   "usd_per_million": {"input": 2.00, "cache_read": 0.10, "output": 10.00},
   "service_tiers": {"batch": {"input": 1.00, "cache_read": 0.05, "output": 5.00}},
   "tiers": [{"above_input_tokens": 200000, "usd_per_million": {"input": 4.00, "output": 15.00}}]}
]}
```

Model names are normalised before lookup. For example, `openai/gpt-6.2-sol` and the dated
snapshot `gpt-6.2-sol-2026-11-20` both find the `gpt-6.2-sol` entry, and a Bedrock name like
`us.anthropic.<model>-v1:0` finds `<model>`.

## Stores

| Store | Writes | Duplicate on retry? |
|---|---|---|
| `PostgresStore.from_dsn(dsn, table="llm_spans")` | multi-row `INSERT … ON CONFLICT DO NOTHING` in chunks of up to 1,000 rows (`method="copy"` uses COPY into a temp table) | no: primary key `(project_id, span_id)` |
| `MySQLStore.from_url("mysql://u:p@host:3306/db")` | `INSERT IGNORE`, sent as multi-row statements by `executemany` | no: same primary key |
| `MongoStore.from_url(url, database=..., ttl_days=30)` | `insert_many(ordered=False)`; duplicate-key errors are ignored | no: `_id` is the span id |
| `JsonlStore("spans.jsonl")` | appends one JSON object per line | possible on retry; the file is append-only |

To create the tables, either run `store.migrate()`, or print the DDL and hand it to your own
migration tool:

```bash
python -m llmtrace ddl postgres --table observability.llm_spans
python -m llmtrace ddl mysql
python -m llmtrace migrate postgres --dsn "$DATABASE_URL"     # or set LLMTRACE_DSN
python -m llmtrace migrate mongo --url mongodb://... --ttl-days 30
```

**Any other database:** pass any object with a `write_spans(rows)` method. Each row is a dict with
the columns in `llmtrace.prepare.COLUMNS`. The method must be safe to call twice with the same
batch, because failed batches are retried. It can also have `shutdown()`.

Notes on behaviour:

- **PostgreSQL:** NUL characters, which PostgreSQL rejects in text and jsonb, are stripped
  rather than failing the batch. Behind PgBouncer in transaction mode, pass
  `kwargs={"prepare_threshold": None}` to `from_dsn`.
- **MySQL:** `INSERT IGNORE` also lets MySQL cut an over-long value (for example a span name over
  255 characters) and log a warning, instead of losing the whole batch.
- **Retention:** spans pile up quickly. In MongoDB use `ttl_days`. In PostgreSQL or MySQL, run a
  scheduled `DELETE FROM llm_spans WHERE start_time < now() - interval '30 days'`, or partition by
  month and drop old partitions.

## Operating it

```python
llmtrace.flush(timeout_s=5)  # block until queued spans are written: end of a Lambda/Cloud Run handler, or tests
llmtrace.stats()             # {'emitted', 'exported', 'dropped_overflow', 'dropped_failed', 'failed_batches', ...}
llmtrace.shutdown()          # runs automatically at exit
```

| Setting (`init`) | Default | What it does |
|---|---|---|
| `batch_size` | 256 | write as soon as this many spans are queued |
| `flush_interval_s` | 1.0 | otherwise write at least this often |
| `max_queue` | 10,000 | beyond this, new spans are dropped and counted, so memory stays bounded |
| `max_retries` | 3 | per batch, with backoff. After 5 failed batches in a row, writes pause for 30 s (circuit breaker). |

**Forking servers** (gunicorn `--preload`, uWSGI, Celery prefork): the exporter thread restarts in
each child. Stores built with `from_dsn`/`from_url` open their connections lazily, and a child opens
its own instead of reusing the parent's. If you pass your own pool or client, create it after the fork.

## Tests

```bash
pip install -e ".[dev,postgres,mysql,mongo]"
pytest                                                    # unit tests; database tests are skipped
LLMTRACE_TEST_PG_DSN=postgresql://... pytest              # + PostgreSQL store and dashboard queries
LLMTRACE_TEST_PG_COPY=1                                   # + the COPY path (real PostgreSQL only)
LLMTRACE_TEST_MYSQL_URL=mysql://... LLMTRACE_TEST_MONGO_URL=mongodb://... pytest
```

Every test run creates its tables under a random name and drops them afterwards.

## Growing past one database (stage 2)

Stage 2 changes how spans travel, not the code that creates them. A span is already a flat row
keyed by `span_id`. When one database is no longer enough, you add a different store, such as one
that produces to Kafka or Redpanda. Writer services then consume those topics and call the same
`PostgresStore` / `MongoStore` / `MySQLStore` adapters, or a ClickHouse one. Application code
and the `llm_spans` schema stay the same.
