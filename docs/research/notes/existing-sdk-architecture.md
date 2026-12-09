# Existing LLM Observability SDK Architecture (LangSmith, Langfuse, OTel GenAI, and peers) — state as of Dec 2026

Research date: 2026-12-08. Most facts come from the SDK source on GitHub `main`, fetched that day, or from the vendors' own docs. Version context at that date:
- Langfuse Python SDK v5.3.0 (2026-12-02) and Langfuse JS/TS SDK v6.2.0 (2026-12-02), both targeting Langfuse server v4. ([langfuse-python releases](https://github.com/langfuse/langfuse-python/releases); [langfuse-js releases](https://github.com/langfuse/langfuse-js/releases))
- The OpenTelemetry GenAI semantic conventions moved to their own repository. Its first standalone release was v0.1.0 on 2026-11-21. ([semantic-conventions-genai releases](https://github.com/open-telemetry/semantic-conventions-genai/releases))

---

## Q1. What is the data model, and exactly which fields are captured per LLM call?

### Takeaway
Both products model a trace as a tree of timed nodes ("runs" in LangSmith, "observations" in Langfuse). Each node has an id, a parent id, a trace id, a type, input and output, and metadata, and LLM nodes add model, parameters, usage, cost and time-to-first-token. Langfuse v4 (2026) made **observations the primary object**: a trace is just the set of observations that share a `trace_id`, and trace-level attributes are copied onto every observation. LangSmith keeps a flat run table and encodes the hierarchy in a sortable `dotted_order` string.

### Cited Findings

**LangSmith run model**
- The run fields are `id` (UUID), `trace_id` (equal to the root run's id), `name`, and `run_type`. The documented `run_type` values are `chain`, `llm`, `embedding`, `prompt`, `tool`, `retriever` and `parser`. — [LangSmith run data format](https://docs.langchain.com/langsmith/run-data-format)
- The SDK's literal type has the same seven values: `RUN_TYPE_T = Literal["tool","chain","llm","retriever","embedding","prompt","parser"]`. — [langsmith-sdk client.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/client.py)
- Timing fields are `start_time`, `end_time`, `first_token_time` ("only for `llm` runs with streaming enabled") and `last_queued_at`. — [LangSmith run data format](https://docs.langchain.com/langsmith/run-data-format)
- Content fields:
  - `inputs` and `outputs`. For llm runs these typically hold a `messages` array.
  - `error`, and `status` (`error`, `pending` or `success`).
  - `events` (used for streaming), `extra`, `serialized` and `tags`.
  - `inputs_s3_urls` and `outputs_s3_urls`.

  — [LangSmith run data format](https://docs.langchain.com/langsmith/run-data-format)
- Hierarchy fields are `parent_run_id`, `parent_run_ids` (all ancestors), `child_run_ids`, `direct_child_run_ids`, and `execution_order` (deprecated). — [LangSmith run data format](https://docs.langchain.com/langsmith/run-data-format)
- Token and cost fields are `total_tokens`, `prompt_tokens`, `completion_tokens`, `total_cost`, `prompt_cost`, `completion_cost` and `price_model_id`. Other fields include `session_id` (the project, i.e. `tracer_session_id`), `reference_example_id`, `in_dataset`, `feedback_stats` and `share_token`. — [LangSmith run data format](https://docs.langchain.com/langsmith/run-data-format)
- **`dotted_order` format:** `<start_time>Z<run_uuid>.<child_start_time>Z<child_uuid>...`, for example `20240919T171648521691Z0e01bf50-...`.
  - The run's `id` is the last 36 characters.
  - The `trace_id` is the first UUID: `dotted_order.split('.')[0].split('Z')[1]`.
  - The `parent_run_id` is the penultimate UUID.
  - Sorting by `dotted_order` lists each parent followed by its descendants.

  — [LangSmith run data format](https://docs.langchain.com/langsmith/run-data-format)
- In the SDK, the run's own segment of `dotted_order` is `st.strftime("%Y%m%dT%H%M%S%fZ") + str(id_)`. Run ids default to **UUIDv7** (`id: UUID = Field(default_factory=uuid7)`), and `run_type` defaults to `"chain"`. — [langsmith-sdk run_trees.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/run_trees.py)
- The client-side `UsageMetadata` TypedDict has these fields:
  - `input_tokens`, `output_tokens`, `total_tokens`.
  - `input_token_details`: `audio`, `cache_creation`, `cache_read`, `ephemeral_5m_input_tokens`, …
  - `output_token_details`: `audio`, `reasoning`.
  - `input_cost`, `output_cost`, `total_cost`, `input_cost_details` and `output_cost_details`. The cost-details keys mirror the token-details keys.

  — [langsmith-sdk schemas.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/schemas.py)
- `wrap_openai` records llm runs with this metadata: `ls_provider` (`openai` or `azure`), `ls_model_type`, `ls_model_name`, `ls_temperature`, `ls_max_tokens`, `ls_stop` and `ls_invocation_params`. It also records `usage_metadata`, built from OpenAI usage by `_create_usage_metadata`. Reasoning parameters such as `reasoning_effort` are included in the inferred invocation parameters. — [langsmith-sdk wrappers/_openai.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/wrappers/_openai.py)

**Langfuse model (v4 server / Python SDK v5 / JS SDK v6)**
- A trace is "the logical grouping of all observations that share the same `trace_id`". Trace-level attributes (`user_id`, `session_id`, `tags`, `metadata`) are propagated by the SDKs to every observation. Each observations-table row holds "the observation-level data plus a copy of the trace-level attributes." A session groups many traces. Environments, releases and versions are also attributes. — [Langfuse data model](https://langfuse.com/docs/observability/data-model)
- Observation types in the SDK:
  - Generation-like: `generation`, `embedding`.
  - Span-like: `span`, `agent`, `tool`, `chain`, `retriever`, `evaluator`, `guardrail`.
  - Point-in-time: `event`.

  — [langfuse-python _client/constants.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/constants.py)
- The **wire format is OTel span attributes**. The exact attribute keys are:
  - Trace level: `langfuse.trace.name`, `user.id`, `session.id`, `langfuse.trace.tags`, `langfuse.trace.public`, `langfuse.trace.metadata`.
  - Observation level: `langfuse.observation.type`, `.metadata`, `.level`, `.status_message`, `.input`, `.output`, `.completion_start_time`, `.model.name`, `.model.parameters`, `.usage_details`, `.cost_details`, `.prompt.name`, `.prompt.version`.
  - Deployment: `langfuse.environment`, `langfuse.release`, `langfuse.version`.
  - Experiments: `langfuse.experiment.*` (dataset id, item id, expected output, …).
  - Internal: `langfuse.internal.as_root` and `langfuse.internal.is_app_root`.

  — [langfuse-python _client/attributes.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/attributes.py)
- Trace-level input and output are **deprecated in Langfuse v4**. Input and output belong on the root observation. — [Langfuse SDK overview](https://langfuse.com/docs/observability/sdk/overview)
- In v4 storage, `events_full` (immutable, full fidelity, with trace attributes on each row) and `events_core` (truncated input/output/metadata, filled by a materialized view) replace the `traces` and `observations` read tables. Legacy traces become virtual root spans with id `t-<trace_id>`. — [Langfuse v3→v4 upgrade guide](https://langfuse.com/self-hosting/upgrade/upgrade-guides/upgrade-v3-to-v4)
- The v4 changelog says "One denormalized observations table replaces read-time joins between traces and observations." Observations are append-only, and "Each completed observation is written once." — [Langfuse v4 changelog](https://langfuse.com/changelog/2026-08-17-langfuse-v4)
- The Langfuse OpenAI drop-in captures:
  - `input`: messages, or `{instructions, input}` for the Responses API.
  - `model_parameters`: including reasoning parameters and `service_tier`.
  - `output`.
  - `completion_start_time`, which gives TTFT on streams.
  - `usage_details`: the provider usage dict passed through with `prompt_tokens_details`, `completion_tokens_details`, `input_tokens_details` and `output_tokens_details` flattened, so cached and reasoning tokens are kept. Embedding usage maps to `{"input": prompt_tokens}`.
  - `cost_details`: set client-side only when the provider returns `usage.cost`, as OpenRouter does (giving `{"total": cost}`).

  — [langfuse-python openai.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/openai.py)
- Cost was historically computed on the server. The v2 ingestion API "tokenized prompts and completions, calculated cost", and in v3 the worker does the tokenization. — [Langfuse v3 infrastructure blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution)
- Scores are not spans. They have their own client consumer (`_task_manager/score_consumer.py`). In v4, `score-create` is the **only** event type the legacy `/api/public/ingestion` endpoint still accepts. — [langfuse-python tree](https://github.com/langfuse/langfuse-python/tree/main/langfuse/_task_manager); [Langfuse v3→v4 upgrade guide](https://langfuse.com/self-hosting/upgrade/upgrade-guides/upgrade-v3-to-v4)

**OTel GenAI / OpenInference equivalents.** See Q5 and Q7 for the field lists. Both put cache and reasoning token breakdowns at the same level as input and output tokens.

### Inferences
- The fields that all of these systems agree on for an LLM call are:
  - ids: trace, span and parent
  - type/kind and name
  - start and end time, plus a first-token time
  - input messages, output messages and system instructions
  - tool definitions
  - request model, response model and invocation parameters
  - finish reasons
  - usage: input, output and total, plus cache-read, cache-write, reasoning and audio/image breakdowns
  - cost: an input/output/total breakdown, or "compute server-side from a price table"
  - status/error/level
  - tags, metadata, user_id, session/conversation id, environment and release/version
  - prompt name/version
- A custom SDK can adopt this union directly.
- LangSmith's `dotted_order` is a cheap way to get hierarchical sort order and ancestry without joins. A UUIDv7 id gives time-ordered ids. These are good design choices to copy if you are not adopting OTel ids.
- Langfuse's v4 move to "write each observation once, immutable, with trace attributes denormalized onto every row" is a strong signal. Emit complete spans on end; do not send create-then-update patches, which forced server-side dedup. Also copy user, session and tags onto every span rather than relying on a separate trace record.

### Gaps
- I did not fetch the full Langfuse OpenAPI schema (https://cloud.langfuse.com/generated/api/openapi.yml), so the exact read-side field names of the v4 observation object (for example `usageDetails` vs `usage_details`) are not verified.
- I found no source for the complete list of LangSmith `input_token_details` keys beyond those quoted. The schema showed `ephemeral_5m_input_tokens`; a 1-hour variant probably exists but was not confirmed.

---

## Q2. How does each SDK capture data (decorators, wrappers, callbacks, OTel)?

### Takeaway
Every vendor offers the same capture surfaces:
1. A function decorator or context manager (`@traceable`, `@observe`, `@track`, Traceloop's `@workflow`/`@task`).
2. Client wrappers that monkey-patch or proxy an LLM client (`wrap_openai`, `langfuse.openai`, `observeOpenAI`).
3. Framework callback handlers, such as a LangChain `CallbackHandler`.
4. Increasingly, the ingestion of third-party OpenTelemetry instrumentation.

Langfuse Python v3+ and JS v4+ are thin layers over the OTel SDK. LangSmith keeps its own run-tree transport but has an optional OTel/hybrid mode.

### Cited Findings
- **Langfuse is built on OTel.** "The Python SDK automatically sets up OpenTelemetry when initializing the client." In JS/TS you register `LangfuseSpanProcessor` (from `@langfuse/otel`) in a `NodeSDK`; that package needs Node.js ≥ 22 and `@opentelemetry/sdk-node@>=0.202.0 <0.300.0`. The main APIs are:
  - Python: `get_client()` (a singleton per `public_key`), `start_as_current_observation(as_type=..., name=...)`, `@observe`, and `propagate_attributes()`.
  - JS: `startActiveObservation` and `startObservation`.

  — [Langfuse SDK overview](https://langfuse.com/docs/observability/sdk/overview); [langfuse-js tracing/src/index.ts](https://github.com/langfuse/langfuse-js/blob/main/packages/tracing/src/index.ts)
- `LangfuseSpanProcessor` (Python) **extends OTel's `BatchSpanProcessor`** and exports with the standard `OTLPSpanExporter` (HTTP/protobuf) to `{base_url}/api/public/otel/v1/traces`. Its headers are:
  - `Authorization: Basic base64(public_key:secret_key)`
  - `x-langfuse-sdk-name`
  - `x-langfuse-sdk-version`
  - `x-langfuse-public-key`
  - `x-langfuse-ingestion-version: 4`

  — [langfuse-python span_processor.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/span_processor.py)
- The Langfuse tracer's instrumentation scope is named `"langfuse-sdk"`. — [langfuse-python constants.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/constants.py)
- **Export filtering.** By default Langfuse exports "Langfuse + GenAI/LLM spans". The default filter keeps three kinds of span:
  - Langfuse spans.
  - Spans that have any `gen_ai.*` attribute.
  - Spans from a known list of LLM instrumentation scopes, including `openinference`, `opentelemetry.instrumentation.openai`/`anthropic`/`langchain`/`bedrock`/…, `langsmith`, `litellm`, `pydantic-ai`, `strands-agents`, `haystack`, `vllm` and `ai` (the Vercel AI SDK).

  Users can override it with `should_export_span` (Python) or `shouldExportSpan` (JS). — [langfuse-python span_filter.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/span_filter.py); [Langfuse SDK overview](https://langfuse.com/docs/observability/sdk/overview)
- **Masking and media are handled at export time.** `LangfuseTransformingSpanExporter` wraps the OTLP exporter. It applies a `mask_otel_spans` function, replacing values with `"<fully masked due to failed mask function>"` if the mask fails. It also extracts base64 media from input/output attributes and uploads it separately through a `MediaManager`, replacing it with a reference. — [langfuse-python span_exporter.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/span_exporter.py); [constants.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/constants.py)
- **`@observe` (Python)** is implemented with `langfuse_client.start_as_current_observation(...)`. It supports `capture_input` and `capture_output`, plus `transform_to_string` for generator outputs. The global default for I/O capture is `LANGFUSE_OBSERVE_DECORATOR_IO_CAPTURE_ENABLED=True`, documented as "may have a performance impact". — [langfuse-python observe.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/observe.py); [environment_variables.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/environment_variables.py)
- In v4/v5 the unified `start_observation()` API with an `as_type` parameter replaces the separate per-type methods. *(From a search-result summary of the Python upgrade guide; the page itself was not fetched.)* — [Langfuse Python v3→v4 upgrade path](https://langfuse.com/docs/observability/sdk/upgrade-path/python-v3-to-v4)
- **The Langfuse LangChain `CallbackHandler`** keeps a map from LangChain `run_id` to Langfuse observation, tracking `parent_run_id` and `root_run_id`. In `on_llm_new_token` it sets `completion_start_time` once per run, which is how TTFT is captured for LangChain streams. — [langfuse-python langchain/CallbackHandler.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/langchain/CallbackHandler.py)
- **LangSmith `@traceable`** takes `run_type` (default `"chain"`), `name`, `metadata`, `tags`, `reduce_fn` (to aggregate streamed or generator outputs) and `process_inputs`/`process_outputs` (for serialization and redaction). — [langsmith-sdk run_helpers.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/run_helpers.py)
- `wrap_openai` wraps the client methods with `traceable(run_type="llm", reduce_fn=_reduce_chat, ...)`. For streams, `_reduce_chat` rebuilds the final message and `usage_metadata` from chunks. Streamed tokens are recorded as `"new_token"` events, from which `first_token_time` is derived. — [langsmith-sdk wrappers/_openai.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/wrappers/_openai.py); [run_helpers.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/run_helpers.py); [run data format](https://docs.langchain.com/langsmith/run-data-format)
- **LangSmith OTel mode.** `TracingMode = Literal["langsmith", "otel", "hybrid"]`. The precedence is:
  1. The `tracing_mode` argument.
  2. The deprecated `otel_enabled` argument.
  3. `LANGSMITH_TRACING_MODE`.
  4. The legacy `OTEL_ENABLED`/`OTEL_ONLY` variables.
  5. The default, `"langsmith"`.

  In hybrid mode each batch goes to both the native endpoint and the OTel exporter. — [langsmith-sdk client.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/client.py); [_background_thread.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/_internal/_background_thread.py)
- LangSmith redaction hooks: `Client(hide_inputs=..., hide_outputs=...)` accepts a bool or a callable. Sampling is set with `LANGSMITH_TRACING_SAMPLING_RATE` (0–1), and **the sampling key is the trace_id**, so whole traces are kept or dropped together. — [langsmith-sdk client.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/client.py)
- Langfuse sampling uses `LANGFUSE_SAMPLE_RATE` (default 1.0). Tracing can be switched off with `LANGFUSE_TRACING_ENABLED`; when off, all calls are no-ops. — [langfuse-python environment_variables.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/environment_variables.py)

### Inferences
- A practical custom design has three layers:
  - **(a)** A core span API: a context manager or decorator over an OTel tracer, or over your own run tree.
  - **(b)** Provider wrappers that normalize usage, including cached and reasoning tokens, and set a first-token timestamp on the first stream chunk.
  - **(c)** An export-time transform stage for masking, truncation and media offload.
- Langfuse shows that (c) fits naturally as a wrapping `SpanExporter`, which keeps it off the hot path.
- Default-on I/O capture in decorators carries a serialization cost. Langfuse warns about it and exposes per-decorator and global switches. Copy that.

### Gaps
- Langfuse JS's `observeOpenAI` and `CallbackHandler` internals were listed but not read line by line.

---

## Q3. How do the SDKs send data to the backend (batching, threads, flush, retries, drop policy, overhead)?

### Takeaway
All of them buffer in memory and export asynchronously from a background worker:
- **Langfuse v3+** inherits OTel `BatchSpanProcessor` semantics: a bounded queue, by default batches of 512 every 5 s, OTLP/HTTP with gzip, and drop-on-overflow.
- **LangSmith** runs its own priority queue (max 10,000 items) drained by an auto-scaling thread pool, in batches of up to 100 runs or 20 MB, over multipart HTTP with optional zstd compression. It retries up to 3 times, then drops the batch, optionally dumping it to disk.

Short-lived processes (serverless, scripts) must call `flush()` or `shutdown()`. Langfuse JS also offers an "immediate" export mode for this.

### Cited Findings

**Langfuse Python v5 (current)**
- Batching settings:
  - `LANGFUSE_FLUSH_AT` defaults to OTel's `OTEL_BSP_MAX_EXPORT_BATCH_SIZE`.
  - `LANGFUSE_FLUSH_INTERVAL` defaults to `OTEL_BSP_SCHEDULE_DELAY`.
  - Both are passed to `BatchSpanProcessor` as `max_export_batch_size` and `schedule_delay_millis` (interval × 1000).

  — [langfuse-python environment_variables.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/environment_variables.py); [span_processor.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/span_processor.py)
- The OTel spec defaults are `OTEL_BSP_SCHEDULE_DELAY=5000` ms, `OTEL_BSP_EXPORT_TIMEOUT=30000` ms, `OTEL_BSP_MAX_QUEUE_SIZE=2048` and `OTEL_BSP_MAX_EXPORT_BATCH_SIZE=512`. — [OTel SDK environment variables spec](https://github.com/open-telemetry/opentelemetry-specification/blob/main/specification/configuration/sdk-environment-variables.md)
- In the OTel Python SDK, the batch processor's queue is `collections.deque([], max_queue_size)`, and it keeps exporting while the queue length is at least the max batch size. — [opentelemetry-python sdk/_shared_internal](https://github.com/open-telemetry/opentelemetry-python/blob/main/opentelemetry-sdk/src/opentelemetry/sdk/_shared_internal/__init__.py)
- Other Langfuse transport settings:
  - `LANGFUSE_TIMEOUT` defaults to 5 s and is used for the export timeout.
  - `LANGFUSE_OTEL_COMPRESSION` is unset by default, which means gzip ("The Langfuse OTLP endpoint only decodes gzip, so deflate is not offered").
  - `LANGFUSE_OTEL_MAX_BATCH_SIZE_BYTES` defaults to 64 MiB; "Oversized batches are dropped before sending and logged".
  - `LANGFUSE_MEDIA_UPLOAD_THREAD_COUNT` defaults to 1 (separate media upload threads).

  — [langfuse-python environment_variables.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/environment_variables.py); [span_processor.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/span_processor.py)
- The OTel Python OTLP HTTP exporter drops a batch whose serialized size exceeds `max_request_size` ("Dropping span batch: serialized size ... exceeds max_request_size"). — [opentelemetry-python OTLP HTTP trace exporter](https://github.com/open-telemetry/opentelemetry-python/blob/main/exporter/opentelemetry-exporter-otlp-proto-http/src/opentelemetry/exporter/otlp/proto/http/trace_exporter/__init__.py)
- Docs: call `langfuse.flush()` "in short-lived applications". Langfuse claims "Fully async requests, meaning Langfuse adds almost no latency" and "SDK errors are caught and logged" ("Cannot break your application"). The data model page warns that buffered traces can be lost without `flush()`. — [Langfuse SDK overview](https://langfuse.com/docs/observability/sdk/overview); [Langfuse data model](https://langfuse.com/docs/observability/data-model)

**Langfuse JS/TS v6 (current)**
- `LangfuseSpanProcessor` has two export modes:
  - `exportMode: "batched"` (the default) uses `BatchSpanProcessor`.
  - `"immediate"` uses `SimpleSpanProcessor`, "Recommended for short-lived environments such as serverless functions… to prevent data loss when the process terminates / is frozen."
- `flushAt` maps to `LANGFUSE_FLUSH_AT`, `flushInterval` (in seconds) to `LANGFUSE_FLUSH_INTERVAL`, and `timeout` to `LANGFUSE_TIMEOUT` (default 5 s).
- The processor exposes `forceFlush()` (spans plus media uploads) and `shutdown()`. The docs say "Shutdown flushes events and is required for short-lived applications" (`sdk.shutdown()`).

— [langfuse-js otel/src/span-processor.ts](https://github.com/langfuse/langfuse-js/blob/main/packages/otel/src/span-processor.ts); [Langfuse SDK overview](https://langfuse.com/docs/observability/sdk/overview)

**Langfuse Python v2 (LEGACY, pre-OTel; rejected by v4 servers)**
- v2 used a custom `TaskManager` with these settings:
  - `queue.Queue(maxsize=100_000)`, filled with `put(block=False)`, so items are dropped on `queue.Full`.
  - `LANGFUSE_THREADS` (default 1) daemon consumer threads.
  - `LANGFUSE_FLUSH_AT` default **15** events and `LANGFUSE_FLUSH_INTERVAL` default **0.5 s**.
  - `LANGFUSE_MAX_RETRIES` default 3, with `backoff.expo`. 4xx errors other than 429 are not retried.
  - `MAX_EVENT_SIZE_BYTES` 1 MB: if an event is too large, the largest of input/output/metadata is dropped until it fits.
  - `MAX_BATCH_SIZE_BYTES` 2.5 MB.
  - An `atexit` shutdown hook.
  - Batches go to `POST /api/public/ingestion` via `batch_post`.

  — [langfuse-python v2.60.0 task_manager.py](https://github.com/langfuse/langfuse-python/blob/v2.60.0/langfuse/_task_manager/task_manager.py); [ingestion_consumer.py](https://github.com/langfuse/langfuse-python/blob/v2.60.0/langfuse/_task_manager/ingestion_consumer.py); [client.py](https://github.com/langfuse/langfuse-python/blob/v2.60.0/langfuse/client.py)
- In v4, `POST /api/public/ingestion` returns 400 for everything except `score-create`. Python SDK ≤ v2 and JS SDK ≤ v3 "are rejected at ingestion". Python SDK v4 and JS v5 work with both v3 and v4 servers; Python v5 and JS v6 require v4. — [Langfuse v3→v4 upgrade guide](https://langfuse.com/self-hosting/upgrade/upgrade-guides/upgrade-v3-to-v4)

**LangSmith Python**
- Constants:
  - `_TRACING_QUEUE_MAX_SIZE = 10_000` (overridable with `LANGSMITH_TRACING_QUEUE_MAX_SIZE`).
  - `_SIZE_LIMIT_BYTES = 20_971_520` (20 MB).
  - `_AUTO_SCALE_UP_QSIZE_TRIGGER = 200`, `_AUTO_SCALE_UP_NTHREADS_LIMIT = 32`, `_AUTO_SCALE_DOWN_NEMPTY_TRIGGER = 4`.
  - `_MULTIPART_INLINE_MAX_BYTES ≈ 20 MB`.

  — [langsmith-sdk _internal/_constants.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/_internal/_constants.py); [client.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/client.py)
- The queue is a `PriorityQueue` (created when `auto_batch_tracing=True`, the default). `_put_tracing_queue` uses `put_nowait`. On `Full` it **drops the item**, logging at most once per 60 s (`_TRACING_DROP_LOG_INTERVAL_S = 60`). — [langsmith-sdk client.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/client.py)
- How the background thread drains the queue:
  - It waits 250 ms for the first item, then drains with a 50 ms block timeout, up to `size_limit` items (default **100** runs per batch, overridable with `BATCH_INGEST_SIZE_LIMIT`) or the byte limit.
  - When `qsize > 200` it spawns extra sub-threads, up to 32.
  - It stops when `client.cleanup()` is called, when the main thread dies, or when the client's refcount shows the thread holds the only reference (a weakref-based lifecycle).

  — [langsmith-sdk _background_thread.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/_internal/_background_thread.py)
- Endpoint and compression:
  - The default endpoint is `POST {api_url}/runs/multipart`. On a 404 the client falls back to `/runs/batch`.
  - If the server advertises `zstd_compression_enabled`, a separate compress-parallel thread buffers zstd-compressed multipart data and flushes every 0.5 s or when the size limit is hit.
  - Compression is disabled in OTel mode or when zstd is unavailable.

  — [langsmith-sdk client.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/client.py); [_background_thread.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/_internal/_background_thread.py)
- Retries:
  - The urllib3 `Retry` is configured with `total=3`, `status_forcelist=[429, 500, 502, 503, 504, 408, 425]`, `backoff_factor=0.5` and `respect_retry_after_header=True`.
  - The multipart send loop adds `attempts=3`.
  - The background send timeout is `(3, 10)` s (connect, read).
  - A 409 conflict is treated as success (`break`).
  - After the final failure the client logs "Failed to multipart ingest runs". It optionally dumps the body to `LANGSMITH_FAILED_TRACES_DIR` (capped by `LANGSMITH_FAILED_TRACES_MAX_MB`), invokes a tracing error callback, and **drops** the batch.

  — [langsmith-sdk client.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/client.py)
- `Client.flush(timeout=None)` flushes the buffered run-ops, `join()`s the tracing queue (or waits on its condition until the deadline), then flushes the compressed buffer. `cleanup()` stops the threads. — [langsmith-sdk client.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/client.py)

**LangSmith JS**
- Settings:
  - `autoBatchTracing` defaults to true.
  - `autoBatchAggregationDelayMs = 250`.
  - `DEFAULT_BATCH_SIZE_LIMIT = 100`.
  - `DEFAULT_MAX_SIZE_BYTES = 1 GB`, used as `maxIngestMemoryBytes` (the in-memory cap on queued data).
  - `traceBatchConcurrency = 5`.
  - The async caller uses `maxRetries: 4`.
  - `blockOnRootRunFinalization` is true when `LANGSMITH_TRACING_BACKGROUND === "false"`, which is used for serverless.
  - The client tracks in-flight drains so `awaitPendingTraceBatches()` can wait for them.

  — [langsmith-sdk js/src/client.ts](https://github.com/langchain-ai/langsmith-sdk/blob/main/js/src/client.ts)

### Inferences
- Common design pattern:
  - A bounded in-memory queue with **non-blocking enqueue that drops on overflow** (never block or raise in the user's request path).
  - A background thread or timer that exports when N items have accumulated or T ms have elapsed.
  - A byte cap per batch, gzip/zstd compression, and a few retries with exponential backoff on 429/5xx (honouring Retry-After).
  - Drop after the retries, optionally spilling to disk.
  - An explicit `flush(timeout)` and `shutdown()`, plus an atexit hook.
- Measured defaults range from Langfuse v2 (15 events / 0.5 s) to OTel (512 spans / 5 s, queue 2048) to LangSmith (100 runs / ~250 ms, queue 10k) to Opik (1000 / 2 s). Choose based on the latency-to-UI you want against request overhead.
- For serverless, offer an "immediate/sync export" mode (Langfuse JS) or a "block on root-run end" option (LangSmith `LANGSMITH_TRACING_BACKGROUND=false`). Do not rely on users remembering `flush()`.
- With OTel's Python batch processor, the overflow behaviour follows the bounded `deque` semantics: adding to a full deque discards from the opposite end. This is inferred from standard Python `deque(maxlen)` behaviour and was not confirmed in OTel docs.

### Gaps
- I did not verify the current OTel Python OTLP/HTTP exporter's retry loop (attempt count and backoff) in source. The relevant file paths changed and grep found no retry code in the fetched modules. The OTLP spec defines 429/502/503/504 as retryable, but this was not re-fetched here.
- No vendor publishes benchmarked overhead numbers. Langfuse claims "almost no latency"; for LangSmith I found no explicit overhead claim.
- The default LangSmith byte limit per batch at the server (`batch_ingest_config.size_limit_bytes`) is fetched from the server's `/info` and was not observed.

---

## Q4. How are nested agent steps linked into a tree (context propagation)?

### Takeaway
All the SDKs keep the "current span/run" in an implicit async-safe context slot: Python `contextvars`, and in Node `AsyncLocalStorage`, either directly or through the OTel context manager. A new span reads that slot to set its parent and `trace_id`, then installs itself for the duration of the call. For cross-process calls they serialize context into HTTP headers: W3C `traceparent`/`baggage` for OTel-based SDKs, and `langsmith-trace` plus `baggage` for LangSmith.

### Cited Findings
- LangSmith Python stores tracing state in `contextvars.ContextVar`s: `_PROJECT_NAME`, `_TAGS`, `_METADATA`, `_TRACING_ENABLED`, `_CLIENT`, and `_PARENT_RUN_TREE_REF`.
  - The parent is stored as a **weakref** to the `RunTree` "to prevent memory leaks when contexts are captured by asyncio operations (call_later, create_task, etc.)".
  - There are also process-wide globals (`_GLOBAL_PROJECT_NAME`, …) for setting values before `asyncio.run`.

  — [langsmith-sdk _internal/_context.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/_internal/_context.py)
- `@traceable` sets `_PARENT_RUN_TREE_REF` for the duration of the call and resets it with the token afterward. It uses `copy_context()` to run its end handlers. A `tracing_context(...)` context manager overrides project, tags, metadata, enabled, client and parent. — [langsmith-sdk run_helpers.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/run_helpers.py)
- `RunTree.create_child(...)` builds the child's `dotted_order` by appending `<start_time>Z<id>` to the parent's. `to_headers()` emits a `langsmith-trace` header (the dotted_order) and a `baggage` header (metadata, tags, project_name, replicas). `from_headers()` rebuilds the parent in a downstream service. — [langsmith-sdk run_trees.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/run_trees.py)
- LangSmith JS uses an `AsyncLocalStorageProviderSingleton` stored on `globalThis[TRACING_ALS_KEY]`. It falls back to a mock ALS in environments without `AsyncLocalStorage`. `getCurrentRunTree` reads `getStore()`. — [langsmith-sdk js/src/singletons/traceable.ts](https://github.com/langchain-ai/langsmith-sdk/blob/main/js/src/singletons/traceable.ts)
- Langfuse uses OTel's context: "the new span will automatically become a child of the currently active span". — [Langfuse SDK overview](https://langfuse.com/docs/observability/sdk/overview)
- `LangfuseSpanProcessor.on_start` reads attributes set by `propagate_attributes()` from the OTel context. These include user_id, session_id, metadata, version, tags and prompt name/version, with span-explicit values taking precedence. The processor writes them onto **every** span, including third-party instrumentation spans. It also computes an "app root" flag using a lock-protected map from span id to export expectation. — [langfuse-python span_processor.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/span_processor.py); [propagation.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/propagation.py)
- Multi-project safety: spans created by a Langfuse tracer carry `public_key` in their instrumentation-scope attributes. A processor rejects spans that belong to another project ("prevents cross-project data leakage"). — [langfuse-python span_processor.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/_client/span_processor.py)
- The Langfuse LangChain handler maps LangChain's own `run_id`/`parent_run_id` callback tree onto Langfuse observations, so LangChain's internal propagation drives the nesting. — [langfuse-python langchain/CallbackHandler.py](https://github.com/langfuse/langfuse-python/blob/main/langfuse/langchain/CallbackHandler.py)
- Opik's `OpikContextStorage` keeps a `ContextVar("current_trace_data")` and a `ContextVar("spans_data_stack")`, which is an explicit stack of open spans. — [opik context_storage.py](https://github.com/comet-ml/opik/blob/main/sdks/python/src/opik/context_storage.py)
- The OTel GenAI conventions allow propagating **only** `gen_ai.conversation.id` through context to nested instrumentations. "Instrumentations SHOULD NOT propagate attributes not listed here." — [semconv-genai docs/gen-ai/README.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/README.md)

### Inferences
- Minimum viable propagation for a custom SDK:
  - One `ContextVar` (Python) or `AsyncLocalStorage` (Node) holding the current span. Copy LangSmith's choice of a weakref holder if contexts may be captured by long-lived tasks.
  - A separate context slot for "propagated attributes" (user, session, tags) that gets stamped onto every child at creation, as Langfuse does.
  - `to_headers()`/`from_headers()` for distributed calls. If you build on OTel you get W3C `traceparent` for free.
- Thread pools do not inherit `contextvars` automatically. All of these SDKs rely on `copy_context()` or explicit parent passing when crossing thread boundaries; LangSmith uses `copy_context()` explicitly.

### Gaps
- I did not read Langfuse JS's context manager setup line by line. The claim that NodeSDK uses an `AsyncLocalStorage`-based OTel context manager comes from general OTel JS knowledge and was not verified in source here.

---

## Q5. What do the OpenTelemetry GenAI semantic conventions specify, and what is their 2026 stability status?

### Takeaway
The GenAI conventions are still **Development** status (not Stable) as of Dec 2026. In 2026 they moved out of the core `semantic-conventions` repo into `open-telemetry/semantic-conventions-genai`, whose first standalone release (v0.1.0, 2026-11-21) carried many breaking renames.
- The core inference span is `gen_ai.client.inference`, named `"{gen_ai.operation.name} {gen_ai.request.model}"` with kind CLIENT.
- It requires `gen_ai.operation.name` and `gen_ai.provider.name`, and records usage including cache-read, cache-write and reasoning tokens.
- Prompt and completion content is **opt-in**, controlled by `OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT`. When captured, it is recorded as structured attributes (`gen_ai.input.messages`, `gen_ai.output.messages`, `gen_ai.system_instructions`, `gen_ai.tool.definitions`).

### Cited Findings
- The old opentelemetry.io GenAI spans page now says the conventions "have moved to the" `open-telemetry/semantic-conventions-genai` repository. — [opentelemetry.io gen-ai-spans (moved notice)](https://opentelemetry.io/docs/specs/semconv/gen-ai/gen-ai-spans/)
- The repo extends the core semantic conventions using Weaver. The GenAI README says "**Status**: Development". Its signals cover:
  - client inference
  - embeddings
  - execute_tool
  - retrieval
  - invoke_agent
  - events
  - exceptions
  - metrics (including token metrics)
  - realtime
  - agent spans
  - provider-specific conventions for Anthropic, Azure AI Inference, AWS Bedrock and OpenAI
  - A2A and MCP

  — [semconv-genai README](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/README.md); [docs/gen-ai/README.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/README.md)
- v0.1.0 is the "First standalone release". It lists changes since core semantic-conventions v1.41.0 ("the last release before GenAI conventions moved") and depends on semantic-conventions v1.45.0. Released 2026-11-21. — [semconv-genai CHANGELOG](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/CHANGELOG.md); [releases](https://github.com/open-telemetry/semantic-conventions-genai/releases)
- Breaking changes in v0.1.0:
  - Usage and metrics:
    - `gen_ai.usage.cache_creation.input_tokens` was renamed to `gen_ai.usage.cache_write.input_tokens`.
    - The `gen_ai.client.token.usage` histogram was replaced by `gen_ai.client.inference.operation.input_tokens` and `.output_tokens`.
    - The new `gen_ai.client.inference.duration` metric replaces `gen_ai.client.operation.duration` for inference.
    - `time_to_first_chunk` was renamed `gen_ai.client.inference.time_to_first_chunk`.
  - Span types and attributes:
    - The span type `gen_ai.inference.client` was renamed to `gen_ai.client.inference`.
    - `gen_ai.request.top_k` changed type from double to int.
    - The `gen_ai.provider.name` value `mistral_ai` became `mistral`.
    - JSON-schema attributes on spans must now be structured values; the JSON-string fallback was removed.
  - Deprecated: `gen_ai.output.messages[].finish_reason`, in favour of `gen_ai.response.finish_reasons`.

  — [semconv-genai CHANGELOG](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/CHANGELOG.md)
- The inference span `gen_ai.client.inference` has span name `{gen_ai.operation.name} {gen_ai.request.model}` (or just `{gen_ai.operation.name}`) and **span kind CLIENT**. — [client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md)
- Inference span attributes by requirement level:
  - **Required:** `gen_ai.operation.name`, `gen_ai.provider.name`.
  - **Conditionally required:** `error.type` (if the operation ended in error), `gen_ai.conversation.id`, `gen_ai.output.type`, `gen_ai.prompt.name`, `gen_ai.prompt.version`, `gen_ai.request.choice.count` (if ≠1), `gen_ai.request.model`, `gen_ai.request.seed`, `gen_ai.request.service_tier`, `gen_ai.request.stream`, `gen_ai.request.top_k`, `gen_ai.response.service_tier`, `server.port`.
  - **Recommended:**
    - Request: `gen_ai.request.max_tokens`, `temperature`, `top_p`, `frequency_penalty`, `presence_penalty`, `stop_sequences`, `reasoning.level`, `previous_response.id`.
    - Response: `gen_ai.response.id`, `gen_ai.response.model`, `gen_ai.response.finish_reasons`, `gen_ai.response.time_to_first_chunk` (streaming).
    - Usage: `gen_ai.usage.input_tokens`, `gen_ai.usage.output_tokens`, `gen_ai.usage.cache_read.input_tokens`, `gen_ai.usage.cache_write.input_tokens`, `gen_ai.usage.reasoning.output_tokens`, and the `gen_ai.usage.{audio,image,text}.{input,output,cache_read.input}_tokens` breakdowns.
    - Other: `gen_ai.conversation.compacted`, `server.address`.
  - **Opt-In:** `gen_ai.input.messages`, `gen_ai.output.messages`, `gen_ai.system_instructions`, `gen_ai.tool.definitions`, `gen_ai.prompt.variables`, plus `*_ref` variants (URIs to external storage, e.g. `s3://…`).

  — [client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md)
- Cache-read, cache-write and audio/image/text input token counts "SHOULD be included in `gen_ai.usage.input_tokens`". `gen_ai.usage.reasoning.output_tokens` "SHOULD be included in `gen_ai.usage.output_tokens`". In other words, totals are inclusive. — [client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md)
- Sampling-relevant attributes that "SHOULD be provided **at span creation time**" are `gen_ai.operation.name`, `gen_ai.provider.name`, `gen_ai.request.model`, `server.address` and `server.port`. — [client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md)
- Well-known `gen_ai.operation.name` values are: `chat`, `create_agent`, `create_memory`, `create_memory_store`, `delete_memory`, `delete_memory_store`, `embeddings`, `execute_tool`, `fetch_response`, `generate_content`, `invoke_agent`, `invoke_runner`, `invoke_workflow`, `plan`, `retrieval` and `text_completion`. — [client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md); [registry gen-ai.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/registry/attributes/gen-ai.md)
- **Content capture.** Capture "is gated by an explicit user opt-in". If configured by environment variable it "MUST be named `OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT`", with values `NO_CONTENT` (default), `SPAN_ONLY`, `EVENT_ONLY` and `SPAN_AND_EVENT`. Invalid values fall back to NO_CONTENT. The setting covers messages, system instructions, tool definitions, tool call arguments and results, retrieval query text, prompt variables, and memory query and records. — [gen-ai-spans.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/gen-ai-spans.md)
- Content attributes "MUST be recorded as AnyValue values conforming to their JSON schemas". Messages use a `role` plus `parts[]` structure with part types `text`, `tool_call` (`id`, `name`, `arguments`) and `tool_call_response`. Instrumentations "MAY support user-defined in-process hooks to handle content upload" to external storage, emitting `*_ref` URIs. — [gen-ai-spans.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/gen-ai-spans.md); [client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md)
- `error.type`, `server.address` and `server.port` are **Stable** (core attributes). All `gen_ai.*` attributes carry the "Development" badge. — [client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md)

### Inferences
- If you build a custom SDK on OTel, emit `gen_ai.*` attributes per v0.1.0 so any OTel backend, Langfuse included, can ingest them. Expect further breaking renames, because the status is still Development; isolate attribute names behind a mapping layer.
- Langfuse's default export filter keeps any span with a `gen_ai.*` attribute (Q2). In practice this makes `gen_ai.*` a lingua franca across backends, alongside the vendor-specific `langfuse.*`, OpenInference `llm.*` and Traceloop `traceloop.*` namespaces.

### Gaps
- I did not find `OTEL_SEMCONV_STABILITY_OPT_IN` / `gen_ai_latest_experimental` mentioned in the new repo's README, GenAI README or spans doc that I grepped. Whether that dual-emit opt-in mechanism still applies to GenAI after the repo move is unverified.
- The agent-span (`invoke_agent`, `create_agent`), execute_tool and event docs were listed but not read in detail.

---

## Q6. Server side: what does the Langfuse backend look like, and why?

### Takeaway
Langfuse v2 was "a single container plus Postgres". Synchronous per-event upserts exhausted Postgres under bursty load. v3 (Dec 2024) moved to the following, all still unchanged in v4:
- a thin ingestion API that writes raw events to S3 and enqueues references in Redis;
- a separate worker that tokenizes, computes cost and writes to ClickHouse;
- Postgres for transactional data.

v4 (Aug 2026) changed only the ClickHouse data model. It replaced mutable traces/observations tables, which needed ReplacingMergeTree dedup and joins, with immutable, denormalized `events` tables, and made OTLP the ingestion path.

### Cited Findings
- v2 problems:
  - "incredibly hard to scale".
  - Ingestion response times of ~50 s during bursts (summer 2023).
  - Prompt p95 latency of 7 s under heavy ingestion.
  - Slow analytics on row storage with large LLM payloads.
  - The old API did a lookup, tokenization, cost calculation and upsert per event, which exhausted Postgres IOPS and sometimes lost events or returned 500s.

  — [Langfuse v3 infrastructure blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution)
- v3 ingestion:
  - The API only checks auth and body format, then persists events to S3 and keeps only references in Redis (the queue and cache).
  - A worker container consumes the queue, rate-limits, tokenizes and writes to ClickHouse.
  - Raw events in S3 enable replay.
  - Redis was chosen over Kafka for self-hostability. ElastiCache network limits were one reason payloads moved to S3.

  — [Langfuse v3 infrastructure blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution)
- ClickHouse design:
  - Updates became inserts, deduplicated with `ReplacingMergeTree`.
  - The worker merges all events for an object ID before inserting, because "90% of all updates are written to the database within 10 seconds".
  - Pain points: duplicates visible for minutes to hours, `FINAL` being costly, and trace↔observation joins exhausting memory.
  - The ordering key starts with projectId and date.

  — [Langfuse v3 infrastructure blog](https://langfuse.com/blog/2024-12-langfuse-v3-infrastructure-evolution)
- v4:
  - The architecture is "unchanged: web/worker containers, PostgreSQL, ClickHouse, Redis, and S3/blob storage". New minimums are ClickHouse 25.12 (for lightweight updates, the JSON type and full-text search), Postgres 15 and Redis 7.0.
  - Ingestion moves to OTel (`POST /api/public/otel/v1/traces`, with the `x-langfuse-ingestion-version: 4` header), and the legacy endpoints return 404/400.
  - The default mode is `events_only`.

  — [Langfuse v3→v4 upgrade guide](https://langfuse.com/self-hosting/upgrade/upgrade-guides/upgrade-v3-to-v4)
- Claimed v4 performance: initial table loads go "from seconds to milliseconds" and dashboards are "at least 10x faster in large projects". Langfuse Cloud became v4-only on 2026-11-16, and self-hosted v3 gets security patches through Jan 2027. These are vendor claims with no methodology given. — [Langfuse v4 changelog](https://langfuse.com/changelog/2026-08-17-langfuse-v4)
- A February 2026 update called v4 "up to 165× faster". This is a vendor marketing figure, seen only in a search result. — [Langfuse February 2026 update](https://langfuse.com/blog/2026-02-28-langfuse-february-update)

### Inferences
- The lesson for a custom backend:
  - Keep the ingest endpoint dumb and fast (auth, validate, persist the raw payload, enqueue).
  - Do enrichment (tokenization, cost, normalization) asynchronously.
  - Store spans in a columnar or OLAP store **as immutable complete rows**.
- The client-side counterpart is to send each span once, at end. Langfuse spent two major versions undoing the "create then patch" pattern of its v2 SDK.

### Gaps
- I did not verify the queue library (the blog does not name BullMQ) or worker concurrency details.

---

## Q7. How do the open-source peers do it (OpenLLMetry/Traceloop, OpenInference/Phoenix, Helicone, LiteLLM, Opik, Lunary)?

### Takeaway
- **OpenLLMetry** and **OpenInference** are both "conventions plus OTel auto-instrumentors". They monkey-patch provider and framework SDKs, emit standard OTel spans with their own attribute namespaces, and use the stock OTel batch or simple span processors.
- **Helicone** is primarily a proxy, with an optional async (OpenLLMetry-based) mode.
- **LiteLLM** exposes callback hooks around every call.
- **Opik** uses its own ContextVar stack plus per-message-type batchers.

### Cited Findings
- **OpenInference (Arize/Phoenix)**
  - It "adds no new signal or wire format"; it is conventions on OTel traces. `openinference.span.kind` is required on every span, with values `LLM`, `CHAIN`, `TOOL`, `RETRIEVER`, `RERANKER`, `EMBEDDING`, `AGENT`, `GUARDRAIL`, `EVALUATOR`, `PROMPT`, `DECISION` and `UNKNOWN`. Lists are flattened with indices (`llm.input_messages.0.message.role`). — [OpenInference spec README](https://github.com/Arize-ai/openinference/blob/main/spec/README.md); [semantic-conventions.md](https://github.com/Arize-ai/openinference/blob/main/spec/attributes/semantic-conventions.md)
  - Attributes:
    - Input/output and identity: `input.value`, `input.mime_type`, `output.value`, `output.mime_type`, `session.id`, `user.id`, `metadata`, `tag.tags`.
    - Model: `llm.system`, `llm.provider`, `llm.model_name`, `llm.invocation_parameters` (a JSON string), `llm.input_messages`, `llm.output_messages`, `llm.tools`.
    - Tokens: `llm.token_count.prompt`, `.completion`, `.total`, `.prompt_details.cache_read`, `.prompt_details.cache_write`, `.prompt_details.cache_input`, `.prompt_details.audio`, `.completion_details.reasoning`, `.completion_details.audio`.
    - Cost: `llm.cost.prompt`, `.completion`, `.total` and detail breakdowns, in USD.

    — [OpenInference semantic-conventions.md](https://github.com/Arize-ai/openinference/blob/main/spec/attributes/semantic-conventions.md)
  - Privacy configuration uses environment variables: `OPENINFERENCE_HIDE_INPUTS`, `_HIDE_OUTPUTS`, `_HIDE_INPUT_MESSAGES`, `_HIDE_OUTPUT_MESSAGES`, `_HIDE_INPUT_IMAGES`, `_HIDE_INPUT_TEXT`, `_HIDE_OUTPUT_TEXT`, `_HIDE_LLM_INVOCATION_PARAMETERS`, `_HIDE_LLM_TOOLS`, `_HIDE_EMBEDDINGS_VECTORS` (which writes `"__REDACTED__"`), `_HIDE_RETRIEVAL_DOCUMENTS`, and others. — [OpenInference trace-config.md](https://github.com/Arize-ai/openinference/blob/main/spec/configuration/trace-config.md)
- **OpenLLMetry (Traceloop)**
  - Custom attributes: `traceloop.span.kind` (`workflow`, `task`, `agent`, `tool`, …), `traceloop.workflow.name`, `traceloop.entity.name`, `.path`, `.version`, `.input`, `.output`, `traceloop.association.properties`, and `traceloop.prompt.*`.
  - Its legacy usage keys differ from the current OTel names: `gen_ai.usage.prompt_tokens`, `gen_ai.usage.completion_tokens`, `llm.usage.total_tokens`, `gen_ai.usage.cache_read_input_tokens`, `gen_ai.usage.cache_creation_input_tokens` and `llm.usage.reasoning_tokens`.

  — [openllmetry semconv_ai/__init__.py](https://github.com/traceloop/openllmetry/blob/main/packages/opentelemetry-semantic-conventions-ai/opentelemetry/semconv_ai/__init__.py)
  - `disable_batch=True`, or running in a notebook, selects `SimpleSpanProcessor`; otherwise it uses `BatchSpanProcessor`. Instrumentors such as the OpenAI and Bedrock ones are initialized per provider. — [openllmetry traceloop-sdk tracing.py](https://github.com/traceloop/openllmetry/blob/main/packages/traceloop-sdk/traceloop/sdk/tracing/tracing.py)
- **Helicone**
  - The gateway/proxy mode routes through `https://gateway.helicone.ai` with `Helicone-Auth: Bearer …` and `Helicone-Target-Url`. — [Helicone gateway docs](https://docs.helicone.ai/getting-started/integration-method/gateway)
  - Proxy vs async: async logging is "not on the critical path", and a Helicone outage "will not affect their application". Caching, custom rate limiting, retries and other gateway features are proxy-only. The async setup links to OpenLLMetry. Custom properties work in both modes. — [Helicone proxy vs async](https://docs.helicone.ai/references/proxy-vs-async)
- **LiteLLM**
  - `CustomLogger` hooks are `log_pre_api_call`, `log_post_api_call`, `log_success_event`, `log_failure_event`, and the async variants `async_log_success_event` and `async_log_failure_event`.
  - There are also per-deployment-attempt hooks that fire on retries and fallbacks.
  - Registration is via `litellm.callbacks = [handler]` or `litellm.success_callback`/`failure_callback`/`input_callback`.
  - kwargs include `model`, `messages`, `response_cost`, `cache_hit`, `litellm_params.metadata`, `standard_logging_object`, start_time and end_time.
  - The docs advise: "Don't block in callback functions".

  — [LiteLLM custom callback docs](https://docs.litellm.ai/docs/observability/custom_callback)
- **Opik (Comet)**
  - Batchers: create-spans and create-traces each flush every 2.0 s with a max of 1000 per batch. Feedback-score and guardrail batchers flush every 1.0 s; experiment items every 3.0 s.
  - `MAX_BATCH_SIZE_MB = 5`, `background_workers = 4`, `file_upload_background_workers = 16`, `request_compression_level = 6`.

  — [opik batch_manager_constuctors.py](https://github.com/comet-ml/opik/blob/main/sdks/python/src/opik/message_processing/batching/batch_manager_constuctors.py); [opik config.py](https://github.com/comet-ml/opik/blob/main/sdks/python/src/opik/config.py)
  - Context uses `ContextVar`s for the current trace and a span stack. — [opik context_storage.py](https://github.com/comet-ml/opik/blob/main/sdks/python/src/opik/context_storage.py)

### Inferences
- There are three capture topologies to choose between:
  - **(1) In-process SDK with async export.** Used by Langfuse, LangSmith, Opik and OpenLLMetry. It adds no network hop and fails open.
  - **(2) Proxy/gateway.** Used by Helicone and LiteLLM proxy. It needs no code changes beyond the base URL and enables caching and rate limits, but it is on the critical path.
  - **(3) Library callbacks.** Used by LiteLLM and LangChain. They are easy to add but tied to one framework.
- A custom SDK can be in-process and OTel-native, then optionally emit `gen_ai.*`, OpenInference `llm.*` and/or `langfuse.*` attribute aliases so the same spans render in Phoenix, Langfuse or any OTLP backend.

### Gaps
- **Lunary**: not researched within the tool budget; no findings.
- I did not read OpenInference's `spec/configuration/genai-semconv.md`, which likely describes mapping to OTel GenAI conventions, or Phoenix server internals.
- I did not read the full LiteLLM `StandardLoggingPayload` field list (a separate spec page).
- Helicone's latency-overhead figures and its proxy failure behaviour are not stated on the pages fetched.
