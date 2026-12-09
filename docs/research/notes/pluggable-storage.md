# Pluggable Storage Layer for an LLM/Agent Tracing SDK (write traces directly to the user's own DB)

Scope: storage-adapter architecture, schema design, write performance, scaling/retention, ORM/driver choices, security/ops, and dashboard queries for LLM trace data (traces, spans/observations, generations with tokens and cost), for Python and Node.js/TypeScript, as of Dec 2026.

Note on evidence: facts marked with a link were verified this session (Dec 2026) from primary sources (official docs or upstream source code on GitHub `main`). Code snippets and DDL under "Inferences" are design proposals I wrote; they are illustrative, not copied from a source. Where a library behavior is stated from general knowledge and was NOT re-verified this session, it is flagged "(unverified this session)".

---

## 1. Adapter/exporter pattern: storage interface, OTel SpanExporter, custom exporters, and how LiteLLM / Phoenix / Langfuse structure storage

### Takeaway
The de-facto contract is OpenTelemetry's `SpanExporter` (`export(batch) -> result`, `shutdown()`, `force_flush()`), driven by a `BatchSpanProcessor` that already provides queuing, batching (default 512 spans / 5 s) and timeouts; an SDK should define its own small async `TraceStore` interface (write_batch / flush / shutdown / migrate) with per-DB backends, and expose an OTel `SpanExporter` adapter on top of it. No widely used, maintained OTel exporter that writes spans *into* PostgreSQL or MongoDB was found; the mature "write OTel spans to your own DB" path in the ecosystem is the Collector's ClickHouse exporter.

### Cited Findings
**OpenTelemetry Python SDK interface (upstream source, `main`)**
- `class SpanExporter` defines exactly three methods: `export(self, spans: Sequence[ReadableSpan]) -> SpanExportResult` ("Exports a batch of telemetry data"), `shutdown(self) -> None` ("Called when the SDK is shut down"), and `force_flush(self, timeout_millis: int = 30000) -> bool`. The docstring says that to export data it "MUST be registered to the Tracer using a `SimpleSpanProcessor` or a `BatchSpanProcessor`." — [opentelemetry-python sdk/trace/export/__init__.py](https://github.com/open-telemetry/opentelemetry-python/blob/main/opentelemetry-sdk/src/opentelemetry/sdk/trace/export/__init__.py)
- `SpanExportResult` is an enum with `SUCCESS = 0` and `FAILURE = 1` (no "retryable" variant). — [same file](https://github.com/open-telemetry/opentelemetry-python/blob/main/opentelemetry-sdk/src/opentelemetry/sdk/trace/export/__init__.py)
- `BatchSpanProcessor` defaults: `_DEFAULT_SCHEDULE_DELAY_MILLIS = 5000`, `_DEFAULT_MAX_EXPORT_BATCH_SIZE = 512`, `_DEFAULT_EXPORT_TIMEOUT_MILLIS = 30000`, `_DEFAULT_MAX_QUEUE_SIZE = 2048`; overridable via env vars `OTEL_BSP_SCHEDULE_DELAY`, `OTEL_BSP_MAX_QUEUE_SIZE`, `OTEL_BSP_MAX_EXPORT_BATCH_SIZE`, `OTEL_BSP_EXPORT_TIMEOUT` or constructor args `max_queue_size`, `schedule_delay_millis`, `max_export_batch_size`, `export_timeout_millis`. — [same file](https://github.com/open-telemetry/opentelemetry-python/blob/main/opentelemetry-sdk/src/opentelemetry/sdk/trace/export/__init__.py)

**OpenTelemetry JS**
- `ExportResult` is `{ code: ExportResultCode; error?: Error }` with `enum ExportResultCode { SUCCESS, FAILED }`. — [opentelemetry-js core ExportResult.ts](https://github.com/open-telemetry/opentelemetry-js/blob/main/packages/opentelemetry-core/src/ExportResult.ts)
- (The JS `SpanExporter` interface page/source could not be fetched this session; see Gaps.)

**OTel Collector ClickHouse exporter (the closest "OTel → your DB" reference implementation)**
- Stability: traces and logs = **beta**, metrics = alpha, profiles = development. — [clickhouseexporter README](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/README.md)
- Config: `create_schema` (default true) runs DDL to create DB/tables, but "for production workloads, it is recommended that you manage your own schema by setting `create_schema` to `false`"; `ttl` (default 0 = no TTL); `async_insert` (default true) enables ClickHouse async inserts; `table_engine` defaults to `MergeTree()`; `timeout` default 5s. — [README](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/README.md)
- Batching lives in the exporter's `sending_queue.batch` (enabled by default; `flush_timeout` 200ms, `min_size` 8192 items, `num_consumers` 10 concurrent inserters). Users migrating from the standalone `batch` processor are told to remove it and use `sending_queue.batch`; for durability across restarts, set `sending_queue.storage` to a storage extension "so queued batches survive a crash (at-least-once delivery)." — [README](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/README.md)
- Performance guide: a single ClickHouse instance (32 cores/128 GB) "can handle around 20 TB (20 Billion) logs per day", compression ratio 7–11; the collector with the ClickHouse exporter "can process around 40k/s logs entry per CPU cores." — [README](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/README.md)
- Multi-tenant caveat: the default schema orders by time and `ServiceName` and keeps tenant-like labels in the `ResourceAttributes` map; for high-cardinality tenant filtering, "set `create_schema: false` and manage the DDL yourself so the attribute participates in the primary key". — [README](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/README.md)

**Community "OTel + Postgres" projects (none are SDK span exporters into Postgres)**
- `w1ll-i-code/pg_otel` is a PostgreSQL plugin that exports *Postgres query plans* as OTel spans (Postgres as a span *source*, not a sink). — [pg_otel](https://github.com/w1ll-i-code/pg_otel)
- Other hits (`otelpgx`, `@opentelemetry/instrumentation-pg`, pganalyze) instrument Postgres *clients/queries*, not store spans. — [pgxotel](https://pkg.go.dev/github.com/b0r1ssh/pgxotel), [pganalyze OTel](https://pganalyze.com/docs/opentelemetry)

**LiteLLM (callback + Postgres via Prisma)**
- Custom callbacks may be a class (recommended for async) or a function, registered via `litellm.input_callback`, `litellm.success_callback`, `litellm.failure_callback`; callbacks should read identity from `kwargs["standard_logging_object"]` (the StandardLoggingPayload) rather than raw metadata. — [LiteLLM custom callback docs](https://docs.litellm.ai/docs/observability/custom_callback), [StandardLoggingPayload spec](https://docs.litellm.ai/docs/proxy/logging_spec)
- Proxy storage is Prisma with `provider = "postgresql"` / `url = env("DATABASE_URL")`; per-request rows live in `LiteLLM_SpendLogs`; writes can be disabled with `general_settings: disable_spend_logs: True` / `disable_error_logs: True`. — [litellm/proxy/schema.prisma](https://github.com/BerriAI/litellm/blob/main/litellm/proxy/schema.prisma), [LiteLLM DB info](https://docs.litellm.ai/docs/proxy/db_info)

**Arize Phoenix (SQLAlchemy over Postgres or SQLite)**
- `PHOENIX_SQL_DATABASE_URL` selects the DB; if unset Phoenix uses a file-based SQLite DB; `PHOENIX_SQL_DATABASE_SCHEMA` places tables in a named Postgres schema (ignored for SQLite). — [Phoenix configuration docs](https://www.arize.com/docs/phoenix/self-hosting/configuration)
- One SQLAlchemy model set serves both dialects using `with_variant`: `JSON_ = JSON().with_variant(postgresql.JSONB(), "postgresql").with_variant(JSONB(), "sqlite")` and `Integer().with_variant(BigInteger(), "postgresql")`; a custom `UtcTimeStamp` TypeDecorator normalizes timestamps; `MetaData(schema=get_env_database_schema(), naming_convention={...})` gives deterministic constraint names for migrations. — [phoenix/db/models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)
- Phoenix release notes list "PostgreSQL read replica" support dated 2026-04-07. — [Phoenix release note 04-07-2026](https://arize.com/docs/phoenix/release-notes/04-2026/04-07-2026-postgresql-read-replica)

**Langfuse (service architecture, for contrast)**
- v3 added: a worker container processing events asynchronously, an S3/Blob store for large objects, and ClickHouse for traces, observations and scores (Postgres retained for transactional data). — [Langfuse v3 stable release changelog](https://langfuse.com/changelog/2024-12-09-Langfuse-v3-stable-release), [Langfuse infra blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution)
- Ingestion endpoint only checks auth and body format; events go to S3 first, a reference is queued in Redis (chosen over Kafka for ease of self-hosting); workers compute final row state and write. — [Langfuse infra blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution), [ClickHouse at agent scale](https://langfuse.com/resources/engineering/clickhouse-at-agent-scale)
- About 60% of Langfuse Cloud observations arrive via the OpenTelemetry endpoint (as of March 2026). — [ClickHouse at agent scale](https://langfuse.com/resources/engineering/clickhouse-at-agent-scale)

### Inferences
- **Layering for a "no tracing service" SDK** (design proposal):
  1. Instrumentation produces OTel-compatible span records (GenAI semantic-convention attributes).
  2. A `BatchSpanProcessor`-style in-process queue (bounded, drop-on-full with a counter) feeds
  3. a **`TraceStore` adapter** (one per backend) that maps spans to rows/documents and does the dialect-specific bulk write.
  4. An optional thin **OTel `SpanExporter` adapter** wrapping any `TraceStore`, so users already on OTel can do `BatchSpanProcessor(DbSpanExporter(PostgresStore(dsn)))`.
- Because OTel `export()` is synchronous in Python and callback-based in JS, and returns only SUCCESS/FAILURE (no retry hint), the adapter should own retries/backoff and idempotency (unique `span_id`, insert-or-ignore) rather than relying on the processor.
- Minimal Python interface (illustrative):
  ```python
  from typing import Protocol, Sequence
  class TraceStore(Protocol):
      async def setup(self) -> None: ...            # run/verify migrations (optional; may be disabled)
      async def write_spans(self, spans: Sequence["SpanRecord"]) -> None: ...  # idempotent, batched
      async def write_scores(self, scores: Sequence["ScoreRecord"]) -> None: ...
      async def flush(self, timeout_s: float = 30) -> bool: ...
      async def shutdown(self) -> None: ...

  # OTel bridge: OTel calls export() on its worker thread; hand off to an asyncio loop owned by the store
  from opentelemetry.sdk.trace.export import SpanExporter, SpanExportResult
  class DbSpanExporter(SpanExporter):
      def __init__(self, store: TraceStore, loop): self.store, self.loop = store, loop
      def export(self, spans):
          fut = asyncio.run_coroutine_threadsafe(self.store.write_spans([to_record(s) for s in spans]), self.loop)
          try: fut.result(timeout=30); return SpanExportResult.SUCCESS
          except Exception: return SpanExportResult.FAILURE
      def shutdown(self): asyncio.run_coroutine_threadsafe(self.store.shutdown(), self.loop).result(30)
      def force_flush(self, timeout_millis=30000): return True
  ```
- Minimal TypeScript interface (illustrative; JS SpanExporter signature from memory, unverified this session):
  ```ts
  export interface TraceStore {
    setup?(): Promise<void>;
    writeSpans(spans: SpanRecord[]): Promise<void>;   // idempotent, batched
    flush(): Promise<void>;
    shutdown(): Promise<void>;
  }
  import { ExportResult, ExportResultCode } from "@opentelemetry/core";
  import type { ReadableSpan, SpanExporter } from "@opentelemetry/sdk-trace-base";
  export class DbSpanExporter implements SpanExporter {
    constructor(private store: TraceStore) {}
    export(spans: ReadableSpan[], cb: (r: ExportResult) => void): void {
      this.store.writeSpans(spans.map(toRecord))
        .then(() => cb({ code: ExportResultCode.SUCCESS }))
        .catch((error) => cb({ code: ExportResultCode.FAILED, error }));
    }
    shutdown() { return this.store.shutdown(); }
    forceFlush() { return this.store.flush(); }
  }
  ```
- LiteLLM's model (callback → one row per LLM request + pre-aggregated daily tables) is the simplest pattern for "generation-only" logging; Phoenix's model (OTel spans → normalized `traces`/`spans` + JSON attributes, one SQLAlchemy codebase for Postgres+SQLite) is the closest precedent for a multi-DB span store; Langfuse's (queue + S3 + worker + ClickHouse) is what you graduate to when in-app direct writes stop scaling — which a "no service" SDK explicitly avoids, so the SDK should make the batching/queue in-process and keep writes append-only.
- A Collector-based path is a legitimate "escape hatch": the SDK can emit OTLP and users who want ClickHouse can run the contrib ClickHouse exporter instead of an in-process ClickHouse adapter.

### Gaps
- Could not fetch the OTel JS `SpanExporter` interface source/typedoc (paths 404'd); signature `export(spans, resultCallback)`, `shutdown(): Promise<void>`, `forceFlush?(): Promise<void>` is from memory and should be verified against `@opentelemetry/sdk-trace-base` 2.x.
- Found no maintained, widely adopted OTel SDK `SpanExporter` (Python or JS) that writes to PostgreSQL or MongoDB, and no Collector-contrib exporter for Postgres/Mongo (contrib search not exhaustive). Did not verify whether any community Postgres exporter exists in collector-contrib.
- Did not inspect Phoenix's ingestion code path (how it batches inserts / handles trace upserts), only its ORM models.

---

## 2. Schema design: relational (Postgres/MySQL/SQL Server/SQLite), MongoDB document model, ClickHouse, and indexes

### Takeaway
Use two core entities — `traces` (one row per trace, with rollups) and `spans`/`observations` (one row per span, `type` = span|generation|event|tool…) — with hot, frequently filtered fields as typed columns (project_id, trace_id, span_id, parent_span_id, name, kind/type, start/end time, status, model, token counts, cost, user_id, session_id) and long-tail payloads (input, output, attributes, metadata) in JSONB/JSON. In MongoDB keep spans in a separate collection (16 MiB document cap and append-style streaming), and in ClickHouse prefer a wide, denormalized, append-only observations table (Langfuse's 2026 direction).

### Cited Findings
**Phoenix (SQLAlchemy; Postgres + SQLite) — real-world reference schema**
- `traces`: `id` (int PK), `project_rowid` FK→projects (CASCADE), `trace_id` (UNIQUE), `project_session_rowid` FK (indexed), `start_time`, `end_time`; index `ix_traces_project_rowid_start_time (project_rowid, start_time DESC)`. — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)
- `spans`: `trace_rowid` FK→traces (CASCADE, indexed), `span_id` (UNIQUE, `sqlite_on_conflict="IGNORE"`), `parent_id` (indexed), `name`, `span_kind`, `start_time` (indexed), `end_time`, `attributes` (JSON/JSONB), `events` (JSON list), `status_code` with CHECK `IN ('OK','ERROR','UNSET')`, `status_message`, `cumulative_error_count`, `cumulative_llm_token_count_prompt`, `cumulative_llm_token_count_completion`, `llm_token_count_prompt`, `llm_token_count_completion`. — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)
- Phoenix keeps `session.id` and `user.id` inside `attributes` JSON and indexes them with **partial expression indexes**: `ix_spans_session_id` on `attributes['session','id']` as string WHERE NOT NULL (same for `ix_spans_user_id`), emitted for both Postgres and SQLite. — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)
- Input/output are not columns; they are hybrid properties reading `attributes[INPUT_VALUE]`/`attributes[OUTPUT_VALUE]`, with `*_first_101_chars` expressions (`substr(..., 1, 101)`) for list views. — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)
- Separate `project_sessions` table (`session_id` UNIQUE, `project_id`, `start_time`, `end_time`; indexes `(project_id, start_time DESC)` and `(project_id, end_time DESC)`). — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)
- Cost in a separate `span_costs` table: `span_rowid`, `trace_rowid`, `span_start_time` (denormalized, indexed), `model_id` FK→`generative_models`, `total_cost`, `total_tokens`, `prompt_cost`, `prompt_tokens`, `completion_cost`, `completion_tokens`, plus `span_cost_details` child rows; index `ix_span_costs_model_id_span_start_time (model_id, span_start_time)`. — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)
- Retention is modeled in-schema: `project_trace_retention_policies` (`cron_expression`, `rule`) referenced by `projects.trace_retention_policy_id`. — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)

**LiteLLM `LiteLLM_SpendLogs` (Postgres via Prisma) — one row per LLM request**
- Fields include `request_id` (PK), `call_type`, `api_key` (hashed), `spend` Float, `total_tokens`/`prompt_tokens`/`completion_tokens` Int, `startTime`, `endTime`, `request_duration_ms`, `completionStartTime` (time-to-first-token), `model`, `model_id`, `model_group`, `custom_llm_provider`, `api_base`, `user`, `metadata` Json (comment: "project_id stored here"), `cache_hit`, `cache_key`, `request_tags` Json, `team_id`, `organization_id`, `end_user`, `requester_ip_address`, `messages` Json, `response` Json, `session_id`, `status`, `mcp_namespaced_tool_name`, `agent_id`, `proxy_server_request` Json, `litellm_call_id`, `created_at`, `updated_at`. — [litellm schema.prisma](https://github.com/BerriAI/litellm/blob/main/litellm/proxy/schema.prisma)
- Indexes: `@@index([startTime])`, `([startTime, request_id])`, `([end_user])`, `([session_id])`, `([litellm_call_id])`, `([api_key, startTime])`. — [litellm schema.prisma](https://github.com/BerriAI/litellm/blob/main/litellm/proxy/schema.prisma)
- Pre-aggregated rollup `LiteLLM_DailyUserSpend`: `date` (String), `user_id`, `api_key`, `model`, `model_group`, `custom_llm_provider`, `endpoint`, BigInt `prompt_tokens`, `completion_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`, `spend`, `api_requests`, `successful_requests`, `failed_requests`, `total_response_time_ms`, …; `@@unique([user_id, date, api_key, model, custom_llm_provider, mcp_namespaced_tool_name, endpoint])` plus indexes on `date`, `(user_id, date)`, `(api_key, date)`, `model`. — [litellm schema.prisma](https://github.com/BerriAI/litellm/blob/main/litellm/proxy/schema.prisma)

**OTel ClickHouse exporter default `otel_traces` schema**
- Columns: `Timestamp DateTime64(9)`, `TraceId`, `SpanId`, `ParentSpanId`, `TraceState`, `SpanName LowCardinality(String)`, `SpanKind`, `ServiceName`, `ResourceAttributes/ScopeAttributes/SpanAttributes Map(LowCardinality(String), String)`, `Duration UInt64`, `StatusCode`, `StatusMessage`, `Events Nested(...)`, `Links Nested(...)`; codecs `ZSTD(3)`, `Delta(8)` on timestamp, `T64` on Duration. — [traces_table.sql](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/internal/sqltemplates/traces_table.sql)
- Indexes: `bloom_filter(0.001)` on `TraceId`, `bloom_filter(0.01)` on map keys/values, `minmax` on `Duration`, `tokenbf_v1` on `lower(SpanName)` (or `text(tokenizer='array')` indexes when full-text search is enabled). — [traces_table.sql](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/internal/sqltemplates/traces_table.sql)
- `PARTITION BY toDate(Timestamp)`, `PRIMARY KEY (ServiceName, SpanName, toDateTime(Timestamp))`, `ORDER BY (ServiceName, SpanName, toDateTime(Timestamp), Timestamp)`, `SETTINGS index_granularity = 8192, ttl_only_drop_parts = 1`. — [traces_table.sql](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/internal/sqltemplates/traces_table.sql)

**Langfuse ClickHouse modeling**
- v3: ordering key starts with `projectId` and date, then item ID; skip indexes on frequently filtered columns; no B-tree indexes so "queries must follow the disk layout"; schema changes required full table rewrites ("every update could take days"). — [Langfuse infra blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution)
- v3: trace↔observation joins took multiple seconds and sometimes exhausted node memory; team removed joins where possible and pushed filters via CTEs. — [Langfuse infra blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution)
- 2026 "observations-first" model: a single wide, mostly immutable observations table with trace-level attributes (`user_id`, `session_id`) denormalized onto every observation; removed the join and read-time dedup; "Initial table loads went from seconds to tens of milliseconds"; tables partitioned monthly, sorted by project and time. A materialized view maintains a derived table with truncated `input`/`output`/`metadata` for list views; only single-record retrieval reads full payloads. — [ClickHouse at agent scale](https://langfuse.com/resources/engineering/clickhouse-at-agent-scale)
- ClickHouse's case study reports the wide-table shift "reduces memory usage by 3x and results in 20x faster analytical queries." — [ClickHouse blog: Langfuse](https://www.clickhouse.com/blog/langfuse-llm-analytics)

**MongoDB constraints relevant to embedding vs referencing**
- "The maximum BSON document size is 16 mebibytes"; larger content requires GridFS; max 100 levels of nesting. — [MongoDB Limits](https://www.mongodb.com/docs/manual/reference/limits/)
- Time series collections (new in 5.0) store data columnar and time-ordered; metadata (`metaField`) is "A label or tag that identifies a data series and rarely changes"; in 6.3+ a compound index on time+metadata is auto-created; update match expressions "can only specify the metaField. You can't update other fields in a time series document"; collections are not for "Unordered data". — [MongoDB Time Series](https://www.mongodb.com/docs/manual/core/timeseries-collections/)

**MySQL JSON**
- JSON columns are validated and stored in an "Optimized storage format"; they "are not indexed directly; instead, you can create an index on a generated column that extracts a scalar value"; document size limited by `max_allowed_packet`; MySQL 8.4 can do partial in-place updates only via `JSON_SET()`, `JSON_REPLACE()`, `JSON_REMOVE()`. — [MySQL 8.4 JSON type](https://dev.mysql.com/doc/refman/8.4/en/json.html)

### Inferences
- **Promote vs JSON rule** (synthesis of Phoenix, LiteLLM, Langfuse): anything used in WHERE/GROUP BY on dashboards (project_id, time, trace_id, user_id, session_id, model, type, status, tokens, cost, latency) becomes a typed column; everything else (prompt messages, completions, tool args, provider params, arbitrary metadata) goes into JSON. Phoenix shows the cost of *not* promoting user/session (it needs expression indexes); LiteLLM shows the opposite (wide typed row).
- Store **cost as NUMERIC/DECIMAL** (not float) in relational DBs and compute it at write time from a versioned price table; LiteLLM and Phoenix both use floats, which is fine for dashboards but not for billing reconciliation.
- Keep **`trace_id`/`span_id` as the OTel hex strings** (32/16 hex chars) or as fixed-size binary (`bytea`/`BINARY(16)`/`UUID`) — strings are simplest across Postgres/MySQL/SQL Server/SQLite/Mongo; binary halves index size.
- Denormalize `project_id`, `user_id`, `session_id`, `trace_name` onto every span (Langfuse 2026 lesson) so most dashboard queries never join traces↔spans.
- Proposed **PostgreSQL DDL** (illustrative):
  ```sql
  CREATE TABLE traces (
    project_id     text        NOT NULL,
    trace_id       text        NOT NULL,             -- 32-hex OTel id
    name           text,
    user_id        text,
    session_id     text,
    start_time     timestamptz NOT NULL,
    end_time       timestamptz,
    status         text        CHECK (status IN ('UNSET','OK','ERROR')),
    input_preview  text,                              -- truncated, e.g. 1 KB
    output_preview text,
    total_input_tokens  bigint  DEFAULT 0,
    total_output_tokens bigint  DEFAULT 0,
    total_cost_usd numeric(18,8) DEFAULT 0,
    tags           text[]      DEFAULT '{}',
    metadata       jsonb       DEFAULT '{}',
    environment    text        DEFAULT 'default',
    release        text,
    PRIMARY KEY (project_id, trace_id, start_time)   -- partition key must be in PK if partitioned
  ) PARTITION BY RANGE (start_time);

  CREATE TABLE spans (
    project_id      text        NOT NULL,
    trace_id        text        NOT NULL,
    span_id         text        NOT NULL,             -- 16-hex
    parent_span_id  text,
    type            text        NOT NULL,             -- 'span'|'generation'|'tool'|'retriever'|'agent'|'event'
    name            text        NOT NULL,
    kind            text,                             -- OTel SpanKind
    start_time      timestamptz NOT NULL,
    end_time        timestamptz,
    duration_ms     double precision GENERATED ALWAYS AS (EXTRACT(EPOCH FROM (end_time - start_time))*1000) STORED,
    completion_start_time timestamptz,                -- TTFT
    status          text        NOT NULL DEFAULT 'UNSET',
    status_message  text,
    -- generation fields (NULL for non-LLM spans)
    provider        text,
    model           text,
    model_parameters jsonb,
    input_tokens    integer,
    output_tokens   integer,
    cache_read_tokens integer,
    reasoning_tokens integer,
    total_tokens    integer,
    cost_usd        numeric(18,8),
    usage_details   jsonb,                            -- provider-specific token breakdown
    -- denormalized trace context
    user_id         text,
    session_id      text,
    -- payloads
    input           jsonb,                            -- or NULL + input_ref when offloaded to S3
    output          jsonb,
    input_ref       text,                             -- s3://bucket/key when > threshold
    output_ref      text,
    attributes      jsonb       DEFAULT '{}',
    events          jsonb       DEFAULT '[]',
    PRIMARY KEY (project_id, span_id, start_time)
  ) PARTITION BY RANGE (start_time);

  CREATE INDEX ON spans (project_id, trace_id);
  CREATE INDEX ON spans (project_id, start_time DESC);
  CREATE INDEX ON spans (project_id, model, start_time) WHERE type = 'generation';
  CREATE INDEX ON spans (project_id, user_id, start_time) WHERE user_id IS NOT NULL;
  CREATE INDEX ON spans (project_id, session_id, start_time) WHERE session_id IS NOT NULL;
  CREATE INDEX ON spans (project_id, start_time) WHERE status = 'ERROR';
  CREATE INDEX ON spans USING gin (attributes jsonb_path_ops);   -- only if ad-hoc attribute filtering is needed
  CREATE INDEX ON traces (project_id, start_time DESC);
  CREATE INDEX ON traces (project_id, session_id, start_time);
  CREATE INDEX ON traces USING gin (tags);
  ```
  Notes: (a) Postgres requires unique/PK constraints on a partitioned table to include the partition key (unverified this session), hence `start_time` in the PK — global uniqueness of `span_id` across partitions is therefore not enforceable; idempotency must rely on deterministic `(project_id, span_id, start_time)`. (b) `jsonb_path_ops` GIN supports `@>` containment only and is smaller than default `jsonb_ops` (unverified this session). (c) GIN indexes slow inserts; omit by default.
- **MySQL 8.x / SQL Server variant**: same columns; `JSON` (MySQL) / `NVARCHAR(MAX)` with `ISJSON` check or SQL Server 2025's native `json` type (unverified this session); index JSON-derived fields via generated columns, e.g. `user_id VARCHAR(128) AS (JSON_UNQUOTE(attributes->'$.user.id')) STORED, INDEX (project_id, user_id, start_time)` (pattern per [MySQL JSON docs](https://dev.mysql.com/doc/refman/8.4/en/json.html)). Prefer promoting to real columns at write time instead. Use `DATETIME(6)` for microsecond timestamps; `DECIMAL(18,8)` for cost.
- **SQLite variant** (local/dev): same logical schema with `TEXT` JSON (SQLite JSON functions / JSONB-as-BLOB in 3.45+ per Phoenix's `JSONB` compile hook), no partitioning; retention by `DELETE ... WHERE start_time < ?` + `VACUUM`/incremental vacuum.
- **MongoDB document shapes** (illustrative) — separate collections, spans keyed by `_id = span_id` for idempotent inserts:
  ```js
  // traces
  { _id: "<project_id>:<trace_id>", projectId, traceId, name, userId, sessionId,
    startTime: ISODate, endTime: ISODate, status: "OK",
    totals: { inputTokens: 1234, outputTokens: 567, costUsd: NumberDecimal("0.0123") },
    tags: ["prod","rag"], metadata: {...}, inputPreview: "...", outputPreview: "..." }
  // spans (one doc per span; never embedded in the trace doc)
  { _id: "<span_id>", projectId, traceId, parentSpanId, type: "generation", name: "chat",
    startTime: ISODate, endTime: ISODate, durationMs: 812, status: "OK",
    model: "gpt-x", provider: "openai",
    usage: { input: 900, output: 120, cacheRead: 0, total: 1020 }, costUsd: NumberDecimal("0.0041"),
    userId, sessionId, input: {...} | null, output: {...} | null,
    inputRef: "s3://...", attributes: {...}, events: [...] }
  // indexes
  db.spans.createIndex({ projectId: 1, traceId: 1 })
  db.spans.createIndex({ projectId: 1, startTime: -1 })
  db.spans.createIndex({ projectId: 1, model: 1, startTime: -1 }, { partialFilterExpression: { type: "generation" } })
  db.spans.createIndex({ projectId: 1, userId: 1, startTime: -1 })
  db.spans.createIndex({ startTime: 1 }, { expireAfterSeconds: 60*60*24*30 })   // TTL, 30 days
  ```
  Why separate: a long agent run can have thousands of spans with multi-KB prompts, which risks the 16 MiB cap ([MongoDB Limits](https://www.mongodb.com/docs/manual/reference/limits/)); `$push`-appending spans into a growing trace document also rewrites a growing document and serializes concurrent span writers on one doc. Embedding is only reasonable for small, bounded sub-structures (span `events`, token `usage`).
- **MongoDB time-series collection** is a poor fit for the primary spans store: spans need per-span lookups by `span_id`/`trace_id`, late-arriving (unordered) data, and occasional updates, while time-series collections restrict updates to `metaField` and are not meant for unordered data ([MongoDB Time Series](https://www.mongodb.com/docs/manual/core/timeseries-collections/)). It *is* a fit for a derived metrics stream (e.g., per-generation `{timestamp, meta:{projectId, model}, tokens, costUsd, latencyMs}`).
- **ClickHouse table** (illustrative, following Langfuse 2026 + OTel exporter):
  ```sql
  CREATE TABLE observations (
    project_id LowCardinality(String), trace_id String, span_id String, parent_span_id String,
    type LowCardinality(String), name LowCardinality(String),
    start_time DateTime64(6), end_time Nullable(DateTime64(6)),
    status LowCardinality(String), model LowCardinality(String), provider LowCardinality(String),
    input_tokens UInt32, output_tokens UInt32, total_tokens UInt32, cost_usd Decimal(18,8),
    user_id String, session_id String, trace_name LowCardinality(String),
    input String CODEC(ZSTD(3)), output String CODEC(ZSTD(3)),
    attributes Map(LowCardinality(String), String),
    event_ts DateTime64(3) DEFAULT now64(3),
    INDEX idx_trace trace_id TYPE bloom_filter(0.001) GRANULARITY 1,
    INDEX idx_user user_id TYPE bloom_filter(0.01) GRANULARITY 1
  ) ENGINE = ReplacingMergeTree(event_ts)          -- or MergeTree if strictly write-once on span end
  PARTITION BY toYYYYMM(start_time)
  ORDER BY (project_id, toDate(start_time), span_id)
  TTL toDateTime(start_time) + INTERVAL 90 DAY
  SETTINGS ttl_only_drop_parts = 1;
  ```

### Gaps
- Could not retrieve Langfuse's actual ClickHouse DDL (migration file paths returned 404; GitHub API listing returned nothing), so exact Langfuse column names/engines for `observations`/`traces` are not quoted here.
- Did not fetch Postgres JSONB/GIN docs this session; `jsonb_path_ops` behavior and the partitioned-table PK rule are stated from general knowledge.
- SQL Server JSON (native `json` type availability by version) not verified.
- MongoDB TTL index docs not fetched (the `expireAfterSeconds` index example is standard but unverified this session); the time-series overview page did not detail `granularity`/`bucketMaxSpanSeconds`/secondary-index limits.
- OTel GenAI semantic-convention attribute names (e.g., `gen_ai.usage.input_tokens`) were out of scope here and not verified.

---

## 3. Write performance: batching, COPY, bulk APIs, pooling, async drivers, upserts vs write-on-end

### Takeaway
Write spans **once, on span end, in batches**, as idempotent inserts (insert-or-ignore on span_id); use the fastest dialect-native bulk path (Postgres binary COPY via asyncpg/psycopg3 or pg-copy-streams; MongoDB `insertMany(ordered:false)`; multi-row INSERT for MySQL/SQL Server; large batches with async_insert for ClickHouse), and handle trace-level rollups with a separate upsert or at query time rather than updating span rows.

### Cited Findings
**PostgreSQL**
- "Use `COPY` to load all the rows in one command, instead of using a series of `INSERT` commands… incurs significantly less overhead for large data loads"; "loading a large number of rows using `COPY` is almost always faster than using `INSERT`, even if `PREPARE` is used and multiple insertions are batched into a single transaction." If COPY is not usable, use a prepared INSERT; with multiple INSERTs "turn off autocommit and just do one commit at the end." Indexes and foreign keys add per-row cost during bulk loads (drop/recreate is suggested for big loads). — [PostgreSQL: Populating a Database](https://www.postgresql.org/docs/current/populate.html)
- asyncpg: `async copy_records_to_table(table_name, *, records, columns=None, schema_name=None, timeout=None, where=None)` — "Copy a list of records to the specified table using binary COPY"; accepts async iterables. `executemany()` is atomic since 0.22.0 ("either all executions succeed, or none at all"). `create_pool(min_size=10, max_size=10, ...)`, `max_inactive_connection_lifetime` 300s, `max_queries` 50000. — [asyncpg API reference](https://magicstack.github.io/asyncpg/current/api/index.html)
- Node: `pg-copy-streams` provides `copyFrom('COPY ... FROM STDIN')` streams for `node-postgres`; pipe a readable source into `client.query(copyFrom(...))` (README uses `pipeline` from `node:stream/promises`); it only works with the pure-JS bindings, not `pg.native`. — [pg-copy-streams (npm)](https://npmjs.com/package/pg-copy-streams)

**MongoDB**
- `insertMany` with `ordered: false`: "if an insert fails, the server continues inserting records. Documents may be reordered by mongod to increase performance"; ordered lists on sharded collections "will generally be slower" because each op waits for the previous. Drivers split arrays into batches of `maxWriteBatchSize` = 100,000. Duplicate `_id` errors under `ordered:false` are reported per-document in `writeErrors` while the rest insert (doc example: 7 docs, 2 dup `_id`s → `insertedCount: 5`). Multi-document inserts are consolidated into a single oplog entry. Bulk inserts of random values into indexed fields can cause WiredTiger cache eviction and slowdowns. — [MongoDB insertMany](https://www.mongodb.com/docs/manual/reference/method/db.collection.insertMany/)
- Motor (async Python driver) "will be deprecated on May 14th, 2026"; the PyMongo Async API "is designed to be a replacement for the Motor library" — swap `AsyncIOMotorClient` for `from pymongo import AsyncMongoClient`. — [PyMongo migration guide](https://www.mongodb.com/docs/languages/python/pymongo-driver/current/reference/migration/)

**ClickHouse**
- OTel exporter guidance: ClickHouse recommends large batches; exporter defaults to batching (min 8192 items, 200ms flush) and `async_insert: true`. — [clickhouseexporter README](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/README.md)
- Langfuse workers "insert large batches, with server-side `async_inserts`". — [ClickHouse at agent scale](https://langfuse.com/resources/engineering/clickhouse-at-agent-scale)
- Row updates in ClickHouse are "an immensely expensive operation"; Langfuse turned updates into inserts into `ReplacingMergeTree` (eventual background dedup), found reading current state before update non-viable (`select_sequential_consistency` "prohibitively expensive"), saw "90% of all updates are written to the database within 10 seconds", and cached events in Redis so the worker could merge all events for an ID before writing. Duplicates persisted for minutes–hours; `FINAL` helped but bypassed skip indexes. — [Langfuse infra blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution)
- Langfuse 2026 then "largely eliminated" updates via the mostly-immutable wide table. — [ClickHouse at agent scale](https://langfuse.com/resources/engineering/clickhouse-at-agent-scale)

**Postgres under trace ingest load (Langfuse v1/v2 experience)**
- Langfuse's Postgres pipeline hit "IOPS exhaustion and CPU consumption when tokenising large strings", lost events/returned 500s in the worst cases, and ingestion latency spiked "up to 50 seconds" by summer 2023; even after moving work to a worker it still needed "too many Postgres IOPS." — [Langfuse infra blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution)

**Phoenix idempotency**
- `spans.span_id` is UNIQUE with `sqlite_on_conflict="IGNORE"` (duplicate span inserts are silently dropped on SQLite). — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)

### Inferences
- **Write-on-end vs start+end upsert**: OTel processors hand spans to exporters on end, so a write-on-end design matches OTel and makes span rows immutable (cheap in every backend, mandatory for ClickHouse). Long-running agent traces still need visibility while in progress: emit an optional lightweight "span started" record into a small `spans_inflight` table (or only update the `traces` row), and never update the main `spans` table. Trace-level rollups (end_time, totals) can be (a) computed at query time from spans, (b) maintained via `INSERT ... ON CONFLICT (project_id, trace_id, start_time) DO UPDATE SET end_time = GREATEST(...), total_cost_usd = traces.total_cost_usd + EXCLUDED.total_cost_usd` (Postgres) — note additive upserts are not retry-safe; prefer recomputing from spans or using `GREATEST`-style idempotent merges.
- **Idempotent retries**: OTel's at-least-once retry plus exporter retries means duplicates will occur. Postgres: COPY cannot do `ON CONFLICT`, so for exactly-once semantics COPY into an unlogged/temp staging table then `INSERT INTO spans SELECT ... ON CONFLICT DO NOTHING` in one transaction; or use multi-row `INSERT ... ON CONFLICT DO NOTHING` / `unnest` arrays for small batches (< a few thousand rows). MongoDB: `_id = span_id` + `ordered:false` naturally tolerates duplicates (per insertMany docs, dup-key errors are per-document). MySQL: `INSERT IGNORE` or `ON DUPLICATE KEY UPDATE span_id = span_id`. ClickHouse: `ReplacingMergeTree` + dedupe at read, or rely on insert deduplication tokens (unverified this session).
- **Batch sizing**: OTel defaults (512 spans / 5 s / queue 2048) are reasonable defaults for direct DB writes; LLM spans are much larger than typical APM spans (prompts), so cap batches by **bytes** as well as count (e.g., 4–8 MB) and offload large payloads first (section 4).
- **Back-pressure**: never block the LLM call path; bounded queue with drop + counter (as OTel BSP does), with an optional disk spool for durability (analogous to the Collector's `sending_queue.storage`).
- **Batched-insert snippets** (illustrative):
  ```python
  # asyncpg: binary COPY into staging, then idempotent merge
  async with pool.acquire() as con, con.transaction():
      await con.execute("CREATE TEMP TABLE IF NOT EXISTS spans_stage (LIKE spans INCLUDING DEFAULTS) ON COMMIT DELETE ROWS")
      await con.copy_records_to_table("spans_stage", records=rows, columns=COLS)
      await con.execute(f"INSERT INTO spans ({','.join(COLS)}) SELECT {','.join(COLS)} FROM spans_stage ON CONFLICT DO NOTHING")

  # psycopg 3 (async) COPY (API from memory, unverified this session)
  async with aconn.cursor() as cur:
      async with cur.copy("COPY spans (project_id, trace_id, span_id, ...) FROM STDIN") as cp:
          for r in rows: await cp.write_row(r)

  # PyMongo Async (Motor replacement)
  from pymongo import AsyncMongoClient
  from pymongo.errors import BulkWriteError
  client = AsyncMongoClient(uri, maxPoolSize=20)
  try:
      await client.traces_db.spans.insert_many(docs, ordered=False)
  except BulkWriteError as e:
      if any(err["code"] != 11000 for err in e.details["writeErrors"]): raise   # ignore dup span_ids
  ```
  ```ts
  // node-postgres: array-unnest INSERT (one round trip, no 65,535-bind-param limit concerns; limit unverified this session)
  await pool.query(
    `INSERT INTO spans (project_id, trace_id, span_id, name, start_time, end_time, model, input_tokens, output_tokens, cost_usd, attributes)
     SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::timestamptz[], $6::timestamptz[],
                          $7::text[], $8::int[], $9::int[], $10::numeric[], $11::jsonb[])
     ON CONFLICT DO NOTHING`, columnsArrays);

  // node-postgres + pg-copy-streams (largest batches)
  import { pipeline } from "node:stream/promises"; import { from as copyFrom } from "pg-copy-streams";
  const client = await pool.connect();
  try { await pipeline(Readable.from(rowsAsCsvLines), client.query(copyFrom("COPY spans_stage FROM STDIN WITH (FORMAT csv)"))); }
  finally { client.release(); }

  // MongoDB Node driver
  await db.collection("spans").insertMany(docs, { ordered: false }).catch((e) => {
    if (e.writeErrors?.some((w: any) => w.code !== 11000)) throw e;   // tolerate duplicate span_ids
  });

  // mysql2 bulk insert (nested-array VALUES ? expansion; unverified this session)
  await pool.query("INSERT IGNORE INTO spans (project_id, trace_id, span_id, ...) VALUES ?", [rows]);
  ```
- **Pooling**: the SDK should accept a user-supplied pool/client (so it shares the app's pool limits) or create a small dedicated pool (e.g., max 2–4 connections) — a tracing writer needs few connections because it writes large, infrequent batches; asyncpg's default `min_size=max_size=10` is too large for a background writer embedded in many app replicas.
- **Serverless/edge** (Lambda, Vercel): no background flush after the response — expose `await tracer.flush()` and document it; consider HTTP-based drivers (e.g., Neon/Supabase HTTP, Mongo Data API alternatives) as optional adapters (not researched).

### Gaps
- No benchmark numbers found this session comparing COPY vs multi-row INSERT vs executemany for span-sized rows; only the qualitative Postgres docs statement.
- psycopg 3 COPY/pipeline-mode `executemany` details, node-postgres bind-parameter limit, mysql2 bulk-insert semantics, and ClickHouse insert-dedup tokens were not re-verified this session.
- SQL Server bulk paths (`SqlBulkCopy`/TDS bulk via `tedious` or `mssql` `bulk()`; `pyodbc fast_executemany`) not researched.

---

## 4. Scaling and retention: partitioning, TimescaleDB, Mongo TTL/time-series, ClickHouse, object storage for payloads

### Takeaway
Retention must be partition-drop, not row-delete: native Postgres range partitioning by day/week/month (with pg_partman or SDK-managed partition creation) or TimescaleDB hypertables (retention + columnstore compression policies); MongoDB TTL indexes on the spans collection; ClickHouse `PARTITION BY` + `TTL` with `ttl_only_drop_parts`. Above "tens of thousands of events per minute" with heavy analytics, Postgres row-store becomes the bottleneck (Langfuse's experience) and ClickHouse is the proven next step; large prompts/responses should be offloaded to S3-compatible storage with a pointer plus a truncated preview column.

### Cited Findings
- **Why Langfuse left Postgres for traces**: Postgres IOPS/CPU exhaustion on ingest, 50 s ingestion latency spikes, "painfully slow" dashboards for enterprise users, and "Row-oriented storage was too heavy on disk when scanning through millions of rows," especially with large LLM blobs. ClickHouse chosen as OLAP, column-oriented, Apache-licensed, and still good at single-row lookups with large columns. Postgres was "perfect for rapid development" early on and remains for transactional data. Targets: p99 < 1 s for the last week of data, < 4 s beyond. — [Langfuse infra blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution)
- Migrating Langfuse to ClickHouse Cloud "cut query latency from minutes to near real-time"; Langfuse joined ClickHouse at the beginning of 2026. — [ClickHouse blog: Langfuse](https://www.clickhouse.com/blog/langfuse-llm-analytics)
- **ClickHouse operational realities at scale** (Langfuse 2026): substring search is a full scan (they use token-based text indexes and reject standalone substring operators on input/output in API v2); deletes are mutations, so retention runs as batched, rate-limited jobs (ClickHouse 25.7+ adds lightweight deletes/updates); smallest addressable unit is an 8,192-row granule; one partition hit ~1,000 parts (150–200 typical); max granule size raised 10→64 MiB; minimum footprint 2 CPU / 8 GiB; Cloud data grew 19x (2024→2025) while node sizes grew 15x; UI/API reads routed to a read-only compute group (`CLICKHOUSE_READ_ONLY_URL`). — [ClickHouse at agent scale](https://langfuse.com/resources/engineering/clickhouse-at-agent-scale)
- OTel ClickHouse exporter uses `PARTITION BY toDate(Timestamp)` with `ttl_only_drop_parts = 1` and a `ttl` setting (default 0 = none). — [traces_table.sql](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/internal/sqltemplates/traces_table.sql), [README](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/README.md)
- **Object storage for payloads**: Langfuse v3 introduced an S3/Blob store for large objects and raw events; writing raw events to S3 enabled replay after errors and reduced web-container CPU; a derived table holds truncated `input`/`output`/`metadata` for list views, with full payloads read only for single-record views. — [Langfuse v3 changelog](https://langfuse.com/changelog/2024-12-09-Langfuse-v3-stable-release), [Langfuse infra blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution), [ClickHouse at agent scale](https://langfuse.com/resources/engineering/clickhouse-at-agent-scale)
- Phoenix stores only the first 101 chars of input/output for list rendering via SQL expressions. — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)
- **TimescaleDB (Tiger Data)**: `add_columnstore_policy()` replaces `add_compression_policy()` (deprecated in TimescaleDB 2.18.0); it takes `after` or `created_before`; a hypertable created with `segmentby`/`orderby` gets a columnstore policy automatically. — [add_columnstore_policy](https://www.tigerdata.com/docs/reference/timescaledb/hypercore/add_columnstore_policy/), [compression policy](https://www.tigerdata.com/docs/use-timescale/latest/compression/compression-policy/)
- `add_retention_policy()` takes `drop_after` or `drop_created_before`; one retention policy per hypertable; integer time columns need `integer_now_func`; retention drops whole chunks, avoiding DELETE + VACUUM overhead. — [add_retention_policy](https://www.tigerdata.com/docs/reference/timescaledb/data-retention/add_retention_policy), [Tiger Data data lifecycle](https://www.tigerdata.com/docs/learn/data-lifecycle)
- **MongoDB time-series collections**: columnar, time-ordered storage, reduced disk and I/O; MongoDB 8.0 deprecates shard keys containing `timeField` (reshard on `metaField`); 9.0 stores them in single namespaces with compressed buckets; zone sharding unsupported. — [MongoDB Time Series](https://www.mongodb.com/docs/manual/core/timeseries-collections/)
- MongoDB documents > 16 MiB require GridFS. — [MongoDB Limits](https://www.mongodb.com/docs/manual/reference/limits/)
- Phoenix models per-project retention policies (cron expression + rule) in the DB. — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)

### Inferences
- **Postgres retention, native partitioning** (illustrative; syntax standard, docs not re-fetched):
  ```sql
  CREATE TABLE spans_2026_12_08 PARTITION OF spans
    FOR VALUES FROM ('2026-12-08') TO ('2026-12-09');
  -- retention: detach then drop (cheap metadata op vs DELETE + VACUUM)
  ALTER TABLE spans DETACH PARTITION spans_2026_09_08 CONCURRENTLY;
  DROP TABLE spans_2026_09_08;
  ```
  Options: (1) SDK ships a `maintain_partitions()` job (create N days ahead, drop older than retention) — no extension needed, works on RDS/Cloud SQL/Azure; (2) pg_partman (`create_parent` + `run_maintenance` via pg_cron/BGW) where the extension is available (unverified this session); (3) TimescaleDB hypertable: `SELECT create_hypertable('spans', by_range('start_time', INTERVAL '1 day'))`, `add_columnstore_policy('spans', after => INTERVAL '7 days')`, `add_retention_policy('spans', drop_after => INTERVAL '90 days')` (create_hypertable syntax unverified this session). Always include a `DEFAULT` partition to avoid insert failures for late/clock-skewed spans.
- Partition granularity: daily partitions for > ~10M spans/day, weekly/monthly below that; keep partition count in the low hundreds.
- **Payload offload policy**: if serialized input/output > threshold (e.g., 64–256 KB), upload to S3/GCS/Azure Blob under `s3://bucket/{project}/{yyyy}/{mm}/{dd}/{trace_id}/{span_id}/input.json`, store `input_ref` + `input_preview` (first ~1 KB) + `input_bytes`/sha256 in the row; apply object-lifecycle rules matching DB retention. This keeps Postgres TOAST/IOPS and Mongo 16 MiB cap in check and mirrors Langfuse's S3 + truncated-preview design. Multi-modal content (images/audio) should always go to object storage.
- **Mongo retention**: TTL index on `startTime` for spans and traces (TTL monitor deletes in the background, not instant); for very high volume, consider monthly collections (`spans_2026_12`) dropped whole, analogous to partition drops.
- **ClickHouse adapter** is the recommended "high-volume" backend in the SDK: write-once spans on end into MergeTree/ReplacingMergeTree, monthly or daily partitions, `TTL ... ttl_only_drop_parts=1`, large batches with `async_insert=1`. Python: `clickhouse-connect`; Node: `@clickhouse/client` (driver specifics unverified this session).
- **Scaling path to document**: SQLite (dev) → Postgres (+partitioning) → Postgres+TimescaleDB columnstore or read replica for dashboards (Phoenix added read-replica support in 2026) → ClickHouse when analytics over hundreds of millions of spans become slow. Pre-aggregated daily rollups (LiteLLM's `DailyUserSpend` pattern) keep Postgres dashboards fast much longer.

### Gaps
- pg_partman, PostgreSQL partitioning docs, MongoDB TTL index docs, `create_hypertable` current syntax, and ClickHouse TTL/MergeTree docs were not fetched this session.
- No published throughput ceiling (spans/sec) for Postgres or MongoDB with LLM-sized payloads was found; Langfuse only reports "tens of thousands of events per minute" for its Postgres era.
- Phoenix's actual retention job implementation was not inspected.

---

## 5. ORM/driver abstraction for multi-DB support (SQLAlchemy; Kysely/Knex/Drizzle/Prisma; separate Mongo adapter)

### Takeaway
Use one dialect-portable schema + query layer per language for SQL (SQLAlchemy Core in Python; Kysely or Drizzle in TypeScript), but implement a per-dialect "fast path" for bulk writes (COPY on Postgres, multi-row INSERT IGNORE on MySQL, bulk copy on SQL Server, `async_insert` on ClickHouse), and a separate, hand-written MongoDB adapter; heavy ORMs (Prisma, SQLAlchemy ORM unit-of-work) are poor fits for the hot write path of a library.

### Cited Findings
- Phoenix demonstrates the "one SQLAlchemy model, multiple dialects" approach: `with_variant` for JSONB vs JSON and BigInteger vs Integer, a custom `JSONB` compile rule for SQLite, `UtcTimeStamp` TypeDecorator, dialect-specific index kwargs (`postgresql_where=`, `sqlite_where=`, `sqlite_on_conflict=`), and a fixed `naming_convention` for constraint names. — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)
- Phoenix supports only Postgres and SQLite (configured via `PHOENIX_SQL_DATABASE_URL`). — [Phoenix configuration](https://www.arize.com/docs/phoenix/self-hosting/configuration)
- LiteLLM uses Prisma with a single `postgresql` provider for its proxy DB. — [litellm schema.prisma](https://github.com/BerriAI/litellm/blob/main/litellm/proxy/schema.prisma)
- asyncpg exposes Postgres-specific binary COPY (`copy_records_to_table`) not available through generic ORMs. — [asyncpg API](https://magicstack.github.io/asyncpg/current/api/index.html)
- MongoDB's Python async story consolidated onto PyMongo Async (`AsyncMongoClient`), with Motor deprecated May 14, 2026. — [PyMongo migration guide](https://www.mongodb.com/docs/languages/python/pymongo-driver/current/reference/migration/)

### Inferences
- **Python**: SQLAlchemy 2.x **Core** (not ORM sessions) for DDL/metadata and portable queries; Alembic for migrations; async via `create_async_engine` with dialect drivers (`postgresql+asyncpg`, `postgresql+psycopg`, `mysql+asyncmy`/`aiomysql`, `mssql+aioodbc`, `sqlite+aiosqlite`) — (driver list from general knowledge, unverified this session). Fast path: when dialect is Postgres and driver is asyncpg, grab the raw connection and use `copy_records_to_table`; else `insert(table).values(list_of_dicts)` with dialect-specific `on_conflict_do_nothing()` (Postgres/SQLite) or `prefix_with("IGNORE")` (MySQL). Keep drivers as optional extras: `pip install mytracer[postgres]`, `[mysql]`, `[mongo]`, `[clickhouse]`.
- **TypeScript**: Kysely (query builder, dialects for Postgres/MySQL/MSSQL/SQLite, no codegen, small) is the best fit for a library that must not impose an ORM on users; Drizzle is also viable (schema-as-code + drizzle-kit migrations) but its schema definitions are per-dialect (`pgTable`/`mysqlTable`/`sqliteTable`), so you maintain N schema files; Knex is mature but less type-safe; Prisma is a poor fit for an embeddable SDK (generated client, engine/binary or driver-adapter setup, a single `provider` per schema, migrations owned by the app) — these characterizations are from general knowledge, unverified this session. Ship driver packages as `peerDependencies` (`pg`, `mysql2`, `mssql`, `better-sqlite3`, `mongodb`, `@clickhouse/client`) and load lazily.
- **Generic vs dialect-specific trade-off**: generic "one adapter for all SQL" gives portability and less code but leaves 5–10x write throughput on the table on Postgres (COPY vs INSERT, per Postgres docs' "almost always faster" statement) and cannot express per-dialect partitioning/TTL/compression DDL. Recommended: generic adapter for schema + reads + small batches; per-dialect overrides for `write_spans()` bulk path and retention/maintenance DDL.
- **Mongo** must be a separate adapter (different data model, no SQL), sharing only the `SpanRecord` → document mapping and the `TraceStore` contract.
- Provide an **"bring your own client"** constructor (`PostgresStore(pool=app_pool)`, `new PostgresStore({ pool })`) so the SDK respects the user's pool, TLS, IAM auth, and observability instrumentation — and mark the SDK's own DB calls as non-traced to avoid recursive tracing.

### Gaps
- Did not fetch current docs for SQLAlchemy 2.x async dialects, Alembic, Kysely, Drizzle, Knex or Prisma (dialect lists, driver-adapter status, migration tooling as of late 2026); characterizations above are from general knowledge.
- No published benchmark comparing SQLAlchemy Core bulk insert vs raw asyncpg COPY for trace-shaped rows was found.

---

## 6. Security/ops: least-privilege credentials, migrations shipped with the SDK, multi-tenancy

### Takeaway
Run the SDK's writer with a dedicated DB role that can only INSERT into the tracing tables (plus SELECT only if upserts/reads are needed), keep DDL/migrations in a separate privileged step (CLI or `setup()` with an admin URL), version the schema with a `schema_migrations` table, and put `project_id` (tenant) as the leading column of every key/index and ClickHouse ORDER BY.

### Cited Findings
- The OTel ClickHouse exporter can auto-create schema (`create_schema: true`) but recommends `create_schema: false` and self-managed DDL for production. — [clickhouseexporter README](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/README.md)
- For high-cardinality tenant filtering on shared tables, the tenant attribute should participate in the primary key/ORDER BY (or a projection). — [clickhouseexporter README](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/main/exporter/clickhouseexporter/README.md)
- Langfuse orders ClickHouse tables by `projectId` first, then date, then ID. — [Langfuse infra blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution)
- Phoenix supports isolating its tables in a dedicated Postgres schema via `PHOENIX_SQL_DATABASE_SCHEMA`, and uses a deterministic constraint `naming_convention` (needed for reliable migrations). — [Phoenix configuration](https://www.arize.com/docs/phoenix/self-hosting/configuration), [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)
- LiteLLM stores the API key as a hash ("Hashed API Token. Not the actual Virtual Key") and records `requester_ip_address`, `messages`, `response` as columns — i.e., trace tables carry sensitive data. — [litellm schema.prisma](https://github.com/BerriAI/litellm/blob/main/litellm/proxy/schema.prisma)
- LiteLLM can disable spend/error log writes entirely (`disable_spend_logs`, `disable_error_logs`). — [LiteLLM DB info](https://docs.litellm.ai/docs/proxy/db_info)

### Inferences
- **Least-privilege roles** (Postgres, illustrative):
  ```sql
  CREATE SCHEMA tracing;
  CREATE ROLE tracing_owner NOLOGIN;                       -- owns tables; used only by migrations
  CREATE ROLE tracing_writer LOGIN PASSWORD '...';
  GRANT USAGE ON SCHEMA tracing TO tracing_writer;
  GRANT INSERT ON ALL TABLES IN SCHEMA tracing TO tracing_writer;        -- COPY FROM needs INSERT
  ALTER DEFAULT PRIVILEGES FOR ROLE tracing_owner IN SCHEMA tracing GRANT INSERT ON TABLES TO tracing_writer;  -- covers new partitions
  -- only if using ON CONFLICT DO UPDATE trace rollups:
  GRANT SELECT, UPDATE (end_time, total_cost_usd, total_input_tokens, total_output_tokens) ON tracing.traces TO tracing_writer;
  CREATE ROLE tracing_reader LOGIN PASSWORD '...';          -- dashboards
  GRANT SELECT ON ALL TABLES IN SCHEMA tracing TO tracing_reader;
  ```
  (Privilege requirements for COPY and ON CONFLICT DO NOTHING/DO UPDATE are from general knowledge; verify against Postgres `INSERT`/`COPY` docs.) MySQL: `GRANT INSERT ON tracing.* TO 'tracing_writer'@'%'`; MongoDB: custom role with only `insert` (and `find` if needed) actions on the tracing collections; ClickHouse: `GRANT INSERT ON tracing.*`.
- **Migrations**: ship versioned DDL per dialect inside the package; run via explicit CLI (`mytracer db migrate --url $ADMIN_URL`) or opt-in `setup(auto_migrate=True)` for dev; record versions in `tracing.schema_migrations`; writer must verify schema version at startup and fail soft (disable tracing + log) rather than crash the host app. Use Alembic (Python) / Kysely Migrator or plain SQL files (Node), but keep the SQL files the single source of truth so both language SDKs share one schema.
- **Multi-tenancy**: `project_id NOT NULL` leading every PK/index; optional Postgres Row-Level Security for dashboard readers (`USING (project_id = current_setting('app.project_id'))`); in Mongo, `projectId` as first field of every compound index (and shard key prefix if sharded).
- **Data protection**: client-side masking/redaction hooks before write (PII in prompts), optional field-level encryption for `input`/`output`, separate retention for payloads (S3 lifecycle) vs metrics rows, and a "metadata-only" mode that stores tokens/cost/latency but not content (analogous to LiteLLM's ability to disable log writes).
- **Failure isolation**: tracing writes must never take down the app — separate small pool, statement timeout on the writer role (`ALTER ROLE tracing_writer SET statement_timeout = '5s'`), circuit breaker after N failures, bounded memory queue.

### Gaps
- No primary source found this session documenting how Langfuse/Phoenix/LiteLLM recommend DB-role privileges for their writers.
- Postgres privilege requirements for COPY and `ON CONFLICT` not re-verified against the docs this session.

---

## 7. Querying for dashboards (cost/day/model, p95 latency, tokens per user, error rate)

### Takeaway
With typed columns for model/tokens/cost/status/user and a time-leading index, every core dashboard metric is a single GROUP BY over `spans` (filtered to `type='generation'` for cost/tokens); percentiles are native in Postgres (`percentile_cont`), ClickHouse (`quantile`), and MongoDB (`$percentile`, unverified version), but not in MySQL; pre-aggregated daily rollup tables (LiteLLM pattern) or ClickHouse are how to keep these fast at volume.

### Cited Findings
- LiteLLM maintains daily aggregate rows (`LiteLLM_DailyUserSpend`) keyed by `(user_id, date, api_key, model, custom_llm_provider, mcp_namespaced_tool_name, endpoint)` with token, spend, request, success/failure counts and `total_response_time_ms`, indexed on `date`, `(user_id, date)`, `(api_key, date)`, `model` — i.e., dashboards read rollups, not raw logs. — [litellm schema.prisma](https://github.com/BerriAI/litellm/blob/main/litellm/proxy/schema.prisma)
- Phoenix computes `latency_ms` as a SQL expression `(end_time - start_time)` and indexes `span_costs (model_id, span_start_time)` for cost-by-model-over-time queries. — [phoenix models.py](https://github.com/Arize-ai/phoenix/blob/main/src/phoenix/db/models.py)
- Langfuse: dashboards on Postgres became "painfully slow for enterprise users"; on ClickHouse, large-project dashboards improved at least 10x for longer durations after the wide-table change; reads are isolated on a read-only compute group. — [Langfuse infra blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution), [ClickHouse at agent scale](https://langfuse.com/resources/engineering/clickhouse-at-agent-scale)

### Inferences
Example queries (illustrative, against the proposed schema):

**PostgreSQL**
```sql
-- Cost & tokens per day per model (last 30 days)
SELECT date_trunc('day', start_time) AS day, model,
       sum(cost_usd) AS cost_usd, sum(input_tokens) AS in_tok, sum(output_tokens) AS out_tok, count(*) AS calls
FROM spans
WHERE project_id = $1 AND type = 'generation' AND start_time >= now() - interval '30 days'
GROUP BY 1, 2 ORDER BY 1, 3 DESC;

-- p50/p95/p99 latency per model
SELECT model,
       percentile_cont(0.5)  WITHIN GROUP (ORDER BY duration_ms) AS p50,
       percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms) AS p95,
       percentile_cont(0.99) WITHIN GROUP (ORDER BY duration_ms) AS p99
FROM spans WHERE project_id = $1 AND type = 'generation' AND start_time >= now() - interval '7 days'
GROUP BY model;

-- Token totals & cost per user
SELECT user_id, sum(total_tokens) AS tokens, sum(cost_usd) AS cost_usd, count(DISTINCT trace_id) AS traces
FROM spans WHERE project_id = $1 AND type = 'generation' AND start_time >= now() - interval '30 days'
GROUP BY user_id ORDER BY cost_usd DESC LIMIT 50;

-- Error rate per day (trace-level)
SELECT date_trunc('day', start_time) AS day,
       avg((status = 'ERROR')::int)::numeric(5,4) AS error_rate, count(*) AS traces
FROM traces WHERE project_id = $1 AND start_time >= now() - interval '30 days'
GROUP BY 1 ORDER BY 1;

-- Full trace tree for the UI
SELECT * FROM spans WHERE project_id = $1 AND trace_id = $2 ORDER BY start_time;
```
TimescaleDB alternative: a continuous aggregate `daily_model_usage` with `time_bucket('1 day', start_time)` refreshed by policy (API not verified this session).

**MySQL 8.x** — no `percentile_cont`; approximate p95 with window functions:
```sql
SELECT model, MIN(duration_ms) AS p95 FROM (
  SELECT model, duration_ms, PERCENT_RANK() OVER (PARTITION BY model ORDER BY duration_ms) AS pr
  FROM spans WHERE project_id = ? AND type = 'generation' AND start_time >= NOW() - INTERVAL 7 DAY
) t WHERE pr >= 0.95 GROUP BY model;
-- cost per day per model
SELECT DATE(start_time) AS day, model, SUM(cost_usd) FROM spans
WHERE project_id = ? AND type = 'generation' AND start_time >= NOW() - INTERVAL 30 DAY GROUP BY day, model;
```
SQL Server: `PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY duration_ms) OVER (PARTITION BY model)` (window form) + `DATETRUNC(day, start_time)` (2022+) (unverified this session).

**MongoDB aggregation**
```js
// cost & tokens per day per model
db.spans.aggregate([
  { $match: { projectId: P, type: "generation", startTime: { $gte: since } } },
  { $group: { _id: { day: { $dateTrunc: { date: "$startTime", unit: "day" } }, model: "$model" },
              costUsd: { $sum: "$costUsd" }, inTok: { $sum: "$usage.input" }, outTok: { $sum: "$usage.output" }, calls: { $sum: 1 } } },
  { $sort: { "_id.day": 1, costUsd: -1 } }
]);
// p95 latency per model ($percentile accumulator; MongoDB 7.0+, unverified this session)
db.spans.aggregate([
  { $match: { projectId: P, type: "generation", startTime: { $gte: since } } },
  { $group: { _id: "$model", p95: { $percentile: { input: "$durationMs", p: [0.95], method: "approximate" } } } }
]);
// error rate per day
db.traces.aggregate([
  { $match: { projectId: P, startTime: { $gte: since } } },
  { $group: { _id: { $dateTrunc: { date: "$startTime", unit: "day" } },
              total: { $sum: 1 }, errors: { $sum: { $cond: [{ $eq: ["$status", "ERROR"] }, 1, 0] } } } },
  { $project: { errorRate: { $divide: ["$errors", "$total"] }, total: 1 } }
]);
```

**ClickHouse**
```sql
SELECT toDate(start_time) AS day, model, sum(cost_usd) AS cost, sum(input_tokens) AS in_tok, sum(output_tokens) AS out_tok
FROM observations WHERE project_id = {p:String} AND type = 'generation' AND start_time >= now() - INTERVAL 30 DAY
GROUP BY day, model ORDER BY day;

SELECT model, quantiles(0.5, 0.95, 0.99)(dateDiff('millisecond', start_time, end_time)) AS lat
FROM observations WHERE project_id = {p:String} AND type = 'generation' AND start_time >= now() - INTERVAL 7 DAY
GROUP BY model;

SELECT toDate(start_time) AS day, countIf(status = 'ERROR') / count() AS error_rate
FROM observations WHERE project_id = {p:String} AND parent_span_id = '' GROUP BY day ORDER BY day;
```
(If using `ReplacingMergeTree`, add `FINAL` or `LIMIT 1 BY span_id` dedup — the Langfuse blog notes `FINAL` bypasses skip indexes.)

- **Rollups**: for Postgres/MySQL/Mongo at scale, the SDK (or a scheduled job) should maintain `daily_usage(project_id, day, model, user_id, calls, errors, input_tokens, output_tokens, cost_usd, sum_latency_ms)` via idempotent upserts keyed on the dimension tuple (LiteLLM's unique-key pattern), and dashboards read rollups for > 7-day ranges.

### Gaps
- MongoDB `$percentile`/`$median` operator version and syntax, MySQL's lack of `PERCENTILE_CONT`, SQL Server `DATETRUNC`/`PERCENTILE_CONT` forms, and TimescaleDB continuous-aggregate API were not verified this session.
- No published dashboard query library from Langfuse/Phoenix was fetched for direct comparison.
