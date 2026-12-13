# Go observability building blocks for an llmtrace Go SDK: prior art, libraries and patterns (state as of December 2026)

Scope: (A) how existing Go tracing and LLM-observability SDKs are built; (B) the Go libraries and patterns that map to each part of the Python `llmtrace` SDK: context nesting, a bounded queue, the background exporter, storage adapters, fork-safety, packaging and testing. These are facts and mechanisms only, not a design. Version numbers are what pkg.go.dev or GitHub showed when fetched on 2026-12-10. Several pkg.go.dev pages showed a "not in the latest version of its module" banner, so a newer patch release may exist. Each such case is flagged.

Context check: Laravel Go is real. Laravel announced a beta on 2 Dec 2026, one day after Laravel Rust. It is an MIT-licensed, 0.x beta, full-stack framework built directly on `net/http` and goroutines, with routing, middleware, sessions, auth, models, queues, mail and workflows — [Laravel blog](https://laravel.com/blog/introducing-laravel-for-go); [AlternativeTo news](https://alternativeto.net/news/2026/12/one-day-after-rust-laravel-expands-beyond-php-with-first-beta-of-laravel-go/). The "Go 1.27+" requirement comes from secondary coverage — [pasqualepillitteri.it](https://pasqualepillitteri.it/en/news/38603/laravel-go-framework-go-language-beta); [flaviocopes guide](https://flaviocopes.com/laravel-go/).

---

## A1. OpenTelemetry Go SDK: how `sdktrace.BatchSpanProcessor` works and how spans propagate via `context.Context`

### Takeaway
The OTel Go `batchSpanProcessor` is almost exactly the Python llmtrace exporter. It has a buffered channel (`chan ReadOnlySpan`, default capacity 2048) and one worker goroutine. That goroutine `select`s on a stop channel, a `time.Timer` (5 s) and the queue, and exports when the batch reaches 512 spans or the timer fires. Enqueue is a non-blocking `select { case q <- s: default: dropped.Add(1) }`. `ForceFlush` pushes a sentinel through the queue. `Shutdown` uses `sync.Once`, closes `stopCh`, waits on a `WaitGroup`, then drains and exports. Spans nest only through an explicitly passed `context.Context`; Go has no implicit equivalent of contextvars.

### Cited Findings
**Defaults and options** (file `sdk/trace/batch_span_processor.go`):
- `DefaultMaxQueueSize = 2048`, `DefaultScheduleDelay = 5000` (ms), `DefaultExportTimeout = 30000` (ms), `DefaultMaxExportBatchSize = 512` — [opentelemetry-go batch_span_processor.go](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)
- If `MaxExportBatchSize > MaxQueueSize`, it is clamped to `min(DefaultMaxExportBatchSize, MaxQueueSize)`. Values are read via the internal `env.BatchSpanProcessor*` helpers — [source](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)
- The spec-defined env vars are `OTEL_BSP_SCHEDULE_DELAY`, `OTEL_BSP_EXPORT_TIMEOUT`, `OTEL_BSP_MAX_QUEUE_SIZE` and `OTEL_BSP_MAX_EXPORT_BATCH_SIZE` — [OTel SDK env-var spec](https://opentelemetry.io/docs/specs/otel/configuration/sdk-environment-variables/)
- `BatchSpanProcessorOptions{MaxQueueSize int; BatchTimeout, ExportTimeout time.Duration; MaxExportBatchSize int; BlockOnQueueFull bool}`. The functional options are `WithMaxQueueSize`, `WithMaxExportBatchSize`, `WithBatchTimeout`, `WithExportTimeout` and `WithBlocking()`. `WithBlocking()` sets `BlockOnQueueFull = true`, which makes `OnEnd` block instead of drop — [source](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)

**Struct and concurrency primitives:**
- The struct holds `queue chan ReadOnlySpan` (buffered, cap `MaxQueueSize`), `dropped atomic.Uint32`, `batch []ReadOnlySpan` guarded by `batchMutex sync.Mutex`, `timer *time.Timer`, `stopWait sync.WaitGroup`, `stopOnce sync.Once`, `stopCh chan struct{}`, `stopped atomic.Bool`, and `inst *observ.BSP`, an instrument for self-observability — [source](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)
- The constructor starts one goroutine with `stopWait.Go(...)`, which runs `processQueue()` and then `drainQueue()` — [source](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go). `sync.WaitGroup.Go` was added in Go 1.25 — [Go 1.25 release notes](https://go.dev/doc/go1.25)

**Request path (`OnEnd` → `enqueue`):**
- `OnEnd` returns early if `stopped` is set or the exporter is nil. Otherwise it calls `enqueueBlockOnQueueFull` or `enqueueDrop`. Unsampled spans are rejected before they are queued. `enqueueDrop` is essentially (abridged):
  ```go
  select {
  case bsp.queue <- sd:
      return true
  default:
      bsp.dropped.Add(1)          // plus inst.ProcessedQueueFull(ctx, 1) metric
  }
  return false
  ```
  — [source](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)
- Only a pointer to an already-built `ReadOnlySpan` crosses the channel. All serialization and network I/O happens in the worker — [source](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)

**Worker loop (`processQueue`), abridged:**
```go
for {
    select {
    case <-bsp.stopCh:
        return
    case <-bsp.timer.C:                 // BatchTimeout elapsed
        bsp.exportSpans(ctx)
    case sd := <-bsp.queue:
        if ffs, ok := sd.(forceFlushSpan); ok { close(ffs.flushed); continue }
        bsp.batchMutex.Lock()
        bsp.batch = append(bsp.batch, sd)
        full := len(bsp.batch) >= bsp.o.MaxExportBatchSize
        bsp.batchMutex.Unlock()
        if full { /* stop+drain timer */ bsp.exportSpans(ctx) }
    }
}
```
- `exportSpans` resets the timer, takes `batchMutex`, and wraps ctx with `context.WithTimeoutCause(ctx, ExportTimeout, "processor export timeout")` when `ExportTimeout > 0`. It then calls `e.ExportSpans` and clears the batch whether or not there was an error. Failed batches are not retried in the BSP; retry is the exporter's job — [source](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)
- It uses a `time.Timer` reset after each export, not a `time.Ticker`. A size-triggered export therefore restarts the 5 s window — [source](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)
- `drainQueue` (runs after stop) reads the channel non-blockingly (`select ... default`). It exports every full batch, then does a final `exportSpans` once the queue is empty — [source](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)

**`ForceFlush(ctx)` and `Shutdown(ctx)`:**
- `ForceFlush` returns `ctx.Err()` if ctx is already done and `nil` after shutdown. Otherwise it enqueues a `forceFlushSpan{flushed: chan}` sentinel with the blocking enqueue, so the sentinel is never dropped. It waits on `flushed`, `stopCh` or `ctx.Done()`, then runs `exportSpans(ctx)` in a goroutine and waits for the result or for ctx to be cancelled — [source](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)
- `Shutdown` runs inside `stopOnce.Do`. It does `stopped.Store(true)`, then a goroutine runs `close(stopCh)`, `stopWait.Wait()` (the worker drains and exports the remainder) and `e.Shutdown(ctx)`, and closes a `wait` channel. The caller `select`s on `wait` vs `ctx.Done()`, so a deadline returns control even if the export is still in flight — [source](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)

**Releases (year inferred from the semconv v1.45.0 publish date of Dec 3, 2026):**
- **v1.48.0 (3 Dec):** `TracerProvider.Shutdown` and `UnregisterSpanProcessor` now wait for in-flight `OnStart`/`OnEnd`/`ForceFlush` calls and must not be called from a SpanProcessor. Adds `semconv/v1.44.0` and `v1.45.0`. Deprecates `bridge/opentracing` and `bridge/opencensus` (final release) and `log/global` (moved to a compatibility module) — [opentelemetry-go releases](https://github.com/open-telemetry/opentelemetry-go/releases)
- **v1.47.0 (2 Oct):** first stable Logs API/SDK. **v1.46.0 (25 Aug):** last release to support Go 1.25, so v1.47+ requires Go 1.26. **v1.45.0 (3 Aug):** experimental self-observability metrics for the *log* `BatchProcessor` — [releases](https://github.com/open-telemetry/opentelemetry-go/releases)
- **Repo structure:** the OTel Go repo is a multi-module repository. Version sets for its modules are declared in `versions.yaml` — [opentelemetry-go versions.yaml](https://github.com/open-telemetry/opentelemetry-go/blob/main/versions.yaml)

**Context propagation:**
- The API is `trace.ContextWithSpan(parent context.Context, span Span) context.Context` and `trace.SpanFromContext(ctx) Span`. `Tracer.Start(ctx, name, ...SpanStartOption) (context.Context, Span)` makes the span found in `ctx` the parent and returns a derived ctx that carries the new span — [pkg.go.dev otel/trace](https://pkg.go.dev/go.opentelemetry.io/otel/trace)
- Go deliberately exposes no goroutine ID or goroutine-local storage — [Go FAQ: no goroutine ID](https://go.dev/doc/faq#no_goroutine_id). There is no implicit context like Python contextvars: the ctx must be passed as a parameter, including into `go func(ctx context.Context){...}(ctx)`.
- Datadog's Go LLM-obs SDK documents the same rule: "When launching a goroutine, pass the parent's returned context" — [Datadog LLM Obs SDK (Go)](https://docs.datadoghq.com/llm_observability/instrumentation/sdk/?tab=go)

### Inferences
- The mapping is nearly 1:1. Python `queue.Queue(maxsize)` + `put_nowait` + drop counter becomes a buffered chan + `select/default` + `atomic.Uint64`. The exporter thread becomes one goroutine. The 1 s / 256 batching becomes a `time.Timer` or `time.Ticker` plus a length check. `flush()` becomes the sentinel-through-queue pattern. `shutdown()` becomes `sync.Once` + `close(stopCh)` + `WaitGroup` + ctx deadline.
- OTel's BSP uses `atomic.Uint32` for `dropped`. A long-running SDK that exposes `stats()["dropped"]` should use `atomic.Uint64`.
- Python contextvars propagate into asyncio tasks automatically. In Go, every API that starts a span must take a `context.Context` and return a new one (the `Tracer.Start` shape). Nesting breaks if user code spawns a goroutine with `context.Background()`.
- A Laravel Go HTTP request already carries `r.Context()` because the framework is on `net/http`. That makes it the natural root carrier, though how Laravel Go exposes the request ctx in its own handler types is not covered here.

### Gaps
- The source excerpt did not show the BSP self-observability metric names (for example `otel.sdk.processor.span.queue.size`) or the opt-in env flag for them. These are not verified.
- Not verified: whether the OTLP exporters' retry (`exporters/otlp/.../internal/retry`) currently depends on `cenkalti/backoff` v5 or a later major version.

---

## A2. OpenTelemetry GenAI semantic conventions: stability as of late 2026, Go support, and schema alignment

### Takeaway
The GenAI conventions now live in a separate repository, `open-telemetry/semantic-conventions-genai`. As of December 2026 they are still marked **Status: Development**, not stable. That repo has no tagged releases, and its schema URL reads "TODO". Go has no official GenAI auto-instrumentation in OTel contrib. Go emitters of `gen_ai.*` come from vendors (Arize OpenInference, Alibaba LoongSuite) or from manual spans.

### Cited Findings
- The old page `opentelemetry.io/docs/specs/semconv/gen-ai/` now carries an "IMPORTANT" notice that the GenAI conventions "have moved" and the page "is no longer maintained in this repository". Moved sub-pages: spans, agent spans, events, metrics, exceptions, MCP, examples, and provider pages for OpenAI, Anthropic, AWS Bedrock and Azure AI Inference — [opentelemetry.io gen-ai](https://opentelemetry.io/docs/specs/semconv/gen-ai/)
- The new repo `open-telemetry/semantic-conventions-genai` uses Weaver, with YAML models in `model/` and docs in `docs/`. Its `reference/` README has a **Python** compliance matrix. The Releases section is empty and the Schema URL is "TODO". It had about 785 commits and 160 open issues — [semantic-conventions-genai](https://github.com/open-telemetry/semantic-conventions-genai)
- `docs/gen-ai/gen-ai-spans.md` is "Status: Development". Most `gen_ai.*` attributes are Development; `error.type`, `server.address` and `server.port` are Stable — [gen-ai-spans.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/gen-ai-spans.md)
- Well-known `gen_ai.operation.name` values (same doc):
  - inference: `chat`, `generate_content`, `text_completion`, `realtime_inference`
  - retrieval: `embeddings`, `retrieval`
  - agents and tools: `create_agent`, `invoke_agent`, `invoke_workflow`, `invoke_runner`, `execute_tool`, `plan`
  - responses and memory: `fetch_response` plus memory ops (`create_memory_store`, `search_memory`, `upsert_memory`, …)
  - other: `user_speech`

  — [gen-ai-spans.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/gen-ai-spans.md)
- For the fetch-response span:
  - Required: `gen_ai.operation.name`, `gen_ai.provider.name`, `gen_ai.response.id`
  - Recommended: `gen_ai.response.model`, `gen_ai.response.finish_reasons`, `server.address`
  - Opt-in content: `gen_ai.output.messages`, `gen_ai.system_instructions`, `gen_ai.tool.definitions`

  Content capture is opt-in. The env var `OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT` takes `NO_CONTENT` (the default), `SPAN_ONLY`, `EVENT_ONLY` or `SPAN_AND_EVENT` — [gen-ai-spans.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/gen-ai-spans.md)
- The attribute registry (`gen_ai.request.model`, `gen_ai.usage.input_tokens`, `gen_ai.usage.output_tokens`, `gen_ai.conversation.id`, `gen_ai.input.messages`, etc.) is published at [semconv registry: gen-ai](https://opentelemetry.io/docs/specs/semconv/registry/attributes/gen-ai/). That page was not re-fetched, so the current status of each attribute is unverified.
- The OpenAI convention is also Development and requires `gen_ai.provider.name = "openai"` — [openai.md (raw)](https://raw.githubusercontent.com/open-telemetry/semantic-conventions-genai/main/docs/gen-ai/openai.md)
- **Go support:**
  - Coralogix's Go guide says there is no GenAI auto-instrumentation in Go; its example wraps `net/http` calls in manual spans — [Coralogix Go manual](https://coralogix.com/docs/user-guides/ai/otel-integration/code-examples/go-manual/index.md)
  - Alibaba's LoongSuite `util-genai` (Go) implements the GenAI semconv attributes, metrics, events and span naming — [Aliyun Go LLM best practices](https://help.aliyun.com/en/agentloop/go-llm-application-custom-burial-best-practices)
  - A community package `openaiconv` provides OpenAI semconv extensions "until upstream ships an equivalent" — [pkg.go.dev openaiconv](https://pkg.go.dev/github.com/ethpandaops/agent-sdk-observability/semconv/openaiconv)
- The Go `semconv` packages ship with the SDK: `semconv/v1.45.0` was published Dec 3, 2026 and the module is at v1.48.0. The visible function index of v1.45.0 had no `GenAI*` entries. The constants section was not visible, so whether `gen_ai.*` keys are generated there is unconfirmed — [pkg.go.dev semconv v1.45.0](https://pkg.go.dev/go.opentelemetry.io/otel/semconv/v1.45.0)

### Inferences
- Alignment is cheap and useful even with a SQL/Mongo backend. Name columns after the `gen_ai.*` attributes (provider name, request and response model, input and output tokens, operation name, conversation id) and use `{operation} {model}`-style span names. That keeps a future OTLP exporter or Langfuse/Phoenix interop a mapping exercise, not a schema migration.
- Because the conventions are Development, attribute names can still change. A version-tagged mapping layer (for example a `schema_version` column) is safer than hard-coding names into DDL.
- The default `NO_CONTENT` matches llmtrace's mask/truncate philosophy: content capture should stay opt-in in Go too.

### Gaps
- Not confirmed: the current `OTEL_SEMCONV_STABILITY_OPT_IN=gen_ai_latest_experimental` guidance after the repo move, and any target date for stability.
- Not verified: whether `go.opentelemetry.io/otel/semconv/v1.4x` still generates `GenAI*` constants after the move.
- Not verified in the new repo: the exact inference span-name rule (`{gen_ai.operation.name} {gen_ai.request.model}`) and the cache-token attribute names. They are defined in documents that were not fetched.

---

## A3. LLM-observability SDKs in Go: what exists, and how they batch, export and expose an API

### Takeaway
No major LLM-observability vendor ships a mature, first-party native Go SDK with its own batching pipeline. The dominant pattern is to build on the OTel Go SDK (`BatchSpanProcessor` + OTLP/HTTP exporter) and add one of the following:
- a thin span-helper API (Traceloop, Datadog `llmobs`),
- client middleware for `openai-go` / `anthropic-sdk-go` (Arize OpenInference, `oiime/langfuse-go`), or
- a proxy (Helicone).

Langfuse has no official Go SDK. It recommends OTLP to `/api/public/otel`, and about six community clients exist.

### Cited Findings
**Langfuse**
- A June 2025 Langfuse discussion: no official or community-supported Go SDK; use the public API or the OTel Go SDK — [langfuse discussion #7436](https://github.com/orgs/langfuse/discussions/7436)
- Langfuse receives OTLP at `/api/public/otel` (traces at `/api/public/otel/v1/traces`) over HTTP/protobuf or HTTP/JSON. gRPC is not supported. Auth is Basic with project keys. Regional hosts are EU (default), US, JP and HIPAA. OTLP replaces the deprecated `POST /api/public/ingestion`. The v4 guidance adds the header `x-langfuse-ingestion-version: 4` — [Langfuse OTel docs](https://langfuse.com/docs/opentelemetry/overview); [Use Langfuse from Go via OTel](https://langfuse.com/resources/engineering/opentelemetry-languages)
- Community Go clients:
  - `jdziat/langfuse-go`: zero external deps, Go 1.23+, fluent builder for traces, spans, generations and scores
  - `AEKurt/langfuse-go`: async batch processing
  - `fugue-labs/langfuse-go`: batch ingestion via the public API
  - `tzilkha/langfuse-go`: OTLP for traces, REST for scores
  - `oiime/langfuse-go`: middleware for the official OpenAI, Anthropic, Gemini and xAI Go SDKs
  - also `git-hulk`, `m1heng` and `optible` clients

  — [jdziat](https://github.com/jdziat/langfuse-go); [AEKurt](https://github.com/AEKurt/langfuse-go); [fugue-labs](https://pkg.go.dev/github.com/fugue-labs/langfuse-go); [tzilkha](https://pkg.go.dev/github.com/tzilkha/langfuse-go); [oiime](https://pkg.go.dev/github.com/oiime/langfuse-go)

**Traceloop go-openllmetry**
- Module `github.com/traceloop/go-openllmetry/traceloop-sdk`. The repo also holds a `semconv-ai` module and a `go.work`, so it is a multi-module repo. It is self-described "early-alpha exploratory", has no tagged releases, 48 stars and an Apache-2.0 licence — [go-openllmetry](https://github.com/traceloop/go-openllmetry)
- API: `sdk.NewClient(ctx, sdk.Config{APIKey: ...})`, `traceloop.LogPrompt(ctx, sdk.Prompt{...}, sdk.TraceloopAttributes{WorkflowName, EntityName})` returns an LLM span, then `llmSpan.LogCompletion(ctx, sdk.Completion{...}, sdk.Usage{...})` and `traceloop.Shutdown(ctx)`. There is no auto-instrumentation: "not many official Go LLM libraries", so logging is manual. It is built on OTel and exports to Traceloop, Datadog, Honeycomb, Grafana, Langfuse and others — [go-openllmetry README](https://github.com/traceloop/go-openllmetry)

**LangSmith**
- The official `github.com/langchain-ai/langsmith-go` is generated by Stainless and needs Go 1.22+. The docs show a v0.25.4 pin. Tracing uses OpenTelemetry and is configured via API-key, endpoint and project env vars — [LangChain Go reference: langsmith](https://reference.langchain.com/go/langsmith); [langsmith tracing](https://reference.langchain.com/go/langsmith/tracing). Community alternatives: `tmc/langsmithgo`, `devalexandre/langsmithgo` — [pkg.go.dev tmc/langsmithgo](https://pkg.go.dev/github.com/tmc/langsmithgo)

**Arize / Phoenix (OpenInference)**
- `openinference-instrumentation-openai-go` is client **middleware**: `option.WithMiddleware(openaiotel.Middleware(otel.Tracer("openai-go-app")))`. It has helpers `instrumentation.WithSession` / `WithUser` and needs Go 1.25+. Arize AX lists v0.1.1+ with `github.com/openai/openai-go/v3` ≥ 3.73.0. A parallel package exists for the Anthropic Go SDK, with span suppression, ctx attribute propagation and PII masking via env. Tracer setup uses `arize-otel-go` or the stock OTel Go SDK. Phoenix states there is no `phoenix-otel-go` wrapper — [Phoenix openai-go](https://arize.com/docs/phoenix/integrations/llm-providers/openai/openai-go-sdk); [Arize AX OpenAI tracing](https://arize.com/docs/ax/integrations/llm-providers/openai/openai-tracing); [Phoenix anthropic-sdk-go](https://www.arize.com/docs/phoenix/integrations/llm-providers/anthropic/anthropic-sdk-go.md); [arize-otel-go](https://pkg.go.dev/github.com/Arize-ai/arize-otel-go)

**Datadog (dd-trace-go v2 `llmobs`)**
- `github.com/DataDog/dd-trace-go/v2/llmobs` is experimental. It needs v2.3.0+ (v2.10.0+ recommended) and Go 1.25+ from v2.8.0. It has no provider integrations; instrumentation is manual. It is enabled via `tracer.Start(tracer.WithLLMObsEnabled(true), tracer.WithLLMObsMLApp(..), tracer.WithLLMObsAgentlessEnabled(true))` and `defer tracer.Stop()` — [Datadog LLM Obs SDK (Go)](https://docs.datadoghq.com/llm_observability/instrumentation/sdk/?tab=go)
- The span constructors `StartLLMSpan`, `StartWorkflowSpan`, `StartAgentSpan`, `StartToolSpan`, `StartTaskSpan`, `StartEmbeddingSpan` and `StartRetrievalSpan` each take ctx and return `(span, ctx)`. Annotation is via `AnnotateLLMIO` and `Annotate(WithAnnotatedMetrics/Tags/Metadata)`, with metric keys such as `llmobs.MetricKeyInputTokens`. `span.Finish(WithError(err))` closes a span. `DD_LLMOBS_SAMPLE_RATE` is unsupported in Go — [Datadog LLM Obs SDK (Go)](https://docs.datadoghq.com/llm_observability/instrumentation/sdk/?tab=go)

**Helicone**
- Helicone is proxy-first: change the provider base URL and add a `Helicone-Auth` header. For Go it offers a manual logger, `github.com/helicone/go-helicone-helpers` (`HeliconeManualLogger`), not a full SDK — [Helicone manual logger Go](https://docs.helicone.ai/getting-started/integration-method/manual-logger-go)

### Inferences
- Three API shapes recur in Go:
  1. explicit span helpers that take and return `ctx` (Datadog, Traceloop, community Langfuse builders)
  2. `openai-go` / `anthropic-sdk-go` `option.WithMiddleware` interceptors that auto-create LLM spans (Arize, oiime)
  3. a proxy
- None of the prior art writes directly to the user's own SQL or Mongo database. llmtrace's direct-to-DB storage adapters have no direct Go precedent, so the exporter half (batching, idempotent writes, breaker) must be built rather than borrowed.
- Building llmtrace-go as an OTel `SpanExporter` (so OTel's BSP does the queueing) is a viable alternative to a hand-rolled queue. It would pull in `go.opentelemetry.io/otel/sdk`, which requires Go 1.26 from v1.47. That is fine under Go 1.27.

### Gaps
- No Go SDK was found for Opik, OpenLIT or Weights & Biases Weave; this was not searched exhaustively.
- Not verified: the internal batch sizes and flush intervals of the community Langfuse Go clients and of Datadog's LLM-obs writer.

---

## B1. Bounded queue with non-blocking enqueue, and the cost of a span enqueue in Go

### Takeaway
The idiomatic and battle-tested form is OTel's: a buffered channel with `select { case ch <- s: default: dropped.Add(1) }`, plus an optional blocking mode. No authoritative published benchmark for the per-span enqueue cost was found, so it must be measured.

### Cited Findings
- OTel `enqueueDrop` uses exactly `select { case bsp.queue <- sd: return true; default: bsp.dropped.Add(1) }`. `queue` is `make(chan ReadOnlySpan, MaxQueueSize)` and `dropped` is `atomic.Uint32`. Queue depth is exposed via a callback on `len(bsp.queue)` — [batch_span_processor.go](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)
- `testing.B.Loop` (Go 1.24) is the current idiom for benchmarks, for example `for b.Loop() { exporter.Enqueue(span) }` — [Go 1.24 release notes](https://go.dev/doc/go1.24)

### Inferences
- In Go the request path should do only three things: build a small struct (preferably a pointer to a pre-sized struct), send it non-blockingly, and return. Masking, truncation, cost, JSON marshalling and DB I/O belong in the worker, as in OTel's BSP.
- Allocation per span (the struct plus attribute maps or slices) will likely dominate the channel send. `b.ReportAllocs()` and `-benchmem` should be part of the overhead benchmark that replaces the Python "10–25 µs" figure.
- Measure the contention mode separately (`b.RunParallel`): one buffered channel is a single contention point under many concurrent HTTP-handler goroutines.

### Gaps
- No authoritative source found for ns/op or allocs/op of `BatchSpanProcessor.OnEnd` or a buffered-channel send in Go 1.26/1.27. This needs a local benchmark.

---

## B2. Background worker lifecycle: start, ticker batching, graceful shutdown, `sync.WaitGroup`, SIGTERM; fork-safety

### Takeaway
Go replaces the exporter thread with one goroutine started at construction. `sync.WaitGroup.Go` (Go 1.25+) tracks it, a stop channel closed under `sync.Once` stops it, and `Shutdown(ctx)` waits for the drain or the ctx deadline. SIGTERM is handled at the application edge with `signal.NotifyContext`. Python's gunicorn/Celery fork hazards largely disappear: Go programs do not `fork()` without `exec`.

### Cited Findings
- OTel's lifecycle: one goroutine via `stopWait.Go`, `stopOnce` + `close(stopCh)`, `stopWait.Wait()`, then `exporter.Shutdown(ctx)`. The caller waits on a done channel or `ctx.Done()` — [batch_span_processor.go](https://raw.githubusercontent.com/open-telemetry/opentelemetry-go/main/sdk/trace/batch_span_processor.go)
- `sync.WaitGroup.Go(f)` was added in Go 1.25 — [Go 1.25 release notes](https://go.dev/doc/go1.25)
- `signal.NotifyContext(parent, sigs...)` returns a ctx that is cancelled on the listed signals — [pkg.go.dev os/signal](https://pkg.go.dev/os/signal#NotifyContext)
- Since Go 1.23, timers and tickers are garbage-collected when unreferenced, and their channels are unbuffered (synchronous). After `Stop`/`Reset` no stale value is received, which removes the old "drain the channel" idiom — [Go 1.23 release notes](https://go.dev/doc/go1.23)
- Kubernetes sends SIGTERM and then waits `terminationGracePeriodSeconds` (default 30 s) before SIGKILL — [Kubernetes pod lifecycle: termination](https://kubernetes.io/docs/concepts/workloads/pods/pod-lifecycle/#pod-termination)
- **Fork:** Go provides `syscall.ForkExec` / `os.StartProcess` (fork immediately followed by exec) but no plain `fork()`. `fork()` copies only the calling thread, so the child would have no working Go runtime or scheduler — [LWN comment on Go and fork](https://lwn.net/Articles/767637/); [golang-dev: why no fork](https://groups.google.com/g/golang-dev/c/8oeJHdNp-Eo); [syscall exec_unix.go](https://go.googlesource.com/go/+/refs/tags/go1.21rc2/src/syscall/exec_unix.go)

### Inferences
- A typical minimal shape (pattern, not a design):
  ```go
  func (e *Exporter) run() {            // started via e.wg.Go(e.run)
      t := time.NewTicker(e.flushEvery)  // e.g. 1s
      defer t.Stop()
      for {
          select {
          case s := <-e.queue:
              e.batch = append(e.batch, s)
              if len(e.batch) >= e.maxBatch { e.export() }   // e.g. 256
          case req := <-e.flushReq:      // Flush(ctx) sends a chan struct{}
              e.drainAndExport(); close(req)
          case <-t.C:
              e.export()
          case <-e.stop:                 // closed once by Shutdown
              e.drainAndExport(); return
          }
      }
  }
  // app edge:
  ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
  defer stop()
  <-ctx.Done()
  sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
  defer cancel()
  _ = exporter.Shutdown(sctx)
  ```
- Fork-safety (Python part 5) turns into a non-issue plus a documentation note. Each Go process, including any queue-worker processes Laravel Go launches via exec, builds its own exporter and goroutine at start-up. No inherited lock or dead-thread state exists.
- A Python `atexit`-style hook has no implicit Go equivalent. `main` returning or `os.Exit` kills goroutines without running deferred work in other goroutines. `Shutdown(ctx)` must be wired into the host framework's shutdown hook or `main`.
- Serverless (for example AWS Lambda with Go) freezes the process between invocations. In that setting, `Flush(ctx)` at the end of each handler is the analogue of the Python `flush()`. Not verified against the Lambda docs.

### Gaps
- Not covered: Laravel Go's lifecycle hooks (service-provider boot and terminate, graceful-shutdown API). These determine where `Start` and `Shutdown` attach.
- No primary Go-team doc stating that fork-without-exec is permanently unsupported. The sources are mailing-list and LWN discussions.

---

## B3. Database drivers and idempotent batch writes (pgx v5, go-sql-driver/mysql, MongoDB Go driver v2; JSON vs JSONB)

### Takeaway
- **PostgreSQL:** pgx v5 offers three idempotent paths:
  - multi-row `INSERT ... ON CONFLICT (span_id) DO NOTHING`, limited to 65,535 bind parameters
  - `pgx.Batch` of single-row inserts, sent in one round trip as an implicit transaction
  - `CopyFrom` into a temp table followed by `INSERT ... SELECT ... ON CONFLICT`. Plain `COPY` aborts the whole load on a duplicate.
- **MySQL:** multi-row `INSERT ... ON DUPLICATE KEY UPDATE span_id = span_id` or `INSERT IGNORE`, limited to 65,535 placeholders per server-side prepared statement.
- **MongoDB:** `_id = span_id` plus unordered `InsertMany`, then treat code 11000 as success (or `BulkWrite` upserts).

### Cited Findings
**pgx v5** (`github.com/jackc/pgx/v5`)
- pkg.go.dev showed **v5.13.0 (Nov 11, 2026)**, with a "not the latest version of its module" banner. It supports Go 1.25+ and PostgreSQL 14+ — [pkg.go.dev pgx/v5](https://pkg.go.dev/github.com/jackc/pgx/v5)
- `func (c *Conn) CopyFrom(ctx, tableName Identifier, columnNames []string, rowSrc CopyFromSource) (int64, error)` uses the binary COPY protocol. Row sources: `pgx.CopyFromRows([][]any)`, `pgx.CopyFromSlice(n, func(i int) ([]any, error))`, `pgx.CopyFromFunc` — [pkg.go.dev pgx/v5](https://pkg.go.dev/github.com/jackc/pgx/v5)
- `pgx.Batch`: `Queue(sql, args...) *QueuedQuery` (with `.Exec(fn)`, `.Query(fn)`, `.QueryRow(fn)` callbacks), `Len()`, and `BeginTx(TxOptions)` (v5.12.0+). `Conn.SendBatch(ctx, *Batch) BatchResults` "sends all queued queries to the server at once". The queries run in an **implicit transaction** unless there is explicit transaction control. `BatchResults.Close()` must be called before the connection is reused. `FailedBatchResults` was added in v5.12.0 — [pkg.go.dev pgx/v5](https://pkg.go.dev/github.com/jackc/pgx/v5)
- COPY cannot do `ON CONFLICT`. The standard workaround is a temp or staging table, `CopyFrom`, then `INSERT INTO t SELECT ... FROM staging ON CONFLICT (...) DO NOTHING` in one transaction. Go's own pkgsite implements this as `CopyUpsert` — [pkgsite internal/database/copy.go](https://go.googlesource.com/pkgsite/+/HEAD/internal/database/copy.go); [Encore: Postgres bulk insert (Nov 2026)](https://encore.dev/articles/postgres-bulk-insert); [Tiger Data upsert docs](https://www.tigerdata.com/docs/use-timescale/latest/write-data/upsert)
- The PostgreSQL wire protocol's Bind message carries the parameter count as Int16, which gives the 65,535-parameter ceiling for one extended-protocol statement — [PostgreSQL protocol message formats](https://www.postgresql.org/docs/current/protocol-message-formats.html)
- `INSERT ... ON CONFLICT (col) DO NOTHING` skips rows that violate a unique constraint — [PostgreSQL INSERT](https://www.postgresql.org/docs/current/sql-insert.html)
- `json` vs `jsonb`:
  - `json` stores an exact text copy and is reparsed on every use.
  - `jsonb` is stored decomposed in binary. It is slightly slower to input but much faster to process, and supports GIN indexing.
  - `jsonb` drops duplicate keys and does not preserve key order.

  — [PostgreSQL JSON types](https://www.postgresql.org/docs/current/datatype-json.html)
- pgx lists JSON/JSONB support and array ↔ slice mapping among its features — [pkg.go.dev pgx/v5](https://pkg.go.dev/github.com/jackc/pgx/v5)

**MySQL** (`github.com/go-sql-driver/mysql` via `database/sql`)
- pkg.go.dev showed **v1.11.0 (Nov 27, 2026)** with a "not latest" banner, MPL-2.0. It needs Go 1.25+ and supports MySQL 8.0+ and MariaDB 10.11+ — [pkg.go.dev go-sql-driver/mysql](https://pkg.go.dev/github.com/go-sql-driver/mysql)
- DSN parameters:
  - `interpolateParams=true` builds the query client-side, saving round trips (not with BIG5/CP932/GB18030/GBK/SJIS charsets)
  - `maxAllowedPacket` (default 64 MiB)
  - `multiStatements`
  - `parseTime`
  - `timeout` / `readTimeout` / `writeTimeout`
  - `rejectReadOnly`
  - `clientFoundRows`

  `MySQLError{Number uint16; SQLState; Message}` with an `Is` method (v1.7.0+) — [pkg.go.dev go-sql-driver/mysql](https://pkg.go.dev/github.com/go-sql-driver/mysql)
- Error 1390 `ER_PS_MANY_PARAM` ("Prepared statement contains too many placeholders") fires above 65,535 parameter markers. The limit is hard-coded and applies to the binary prepared-statement protocol, so the fix is to chunk so that rows × columns < 65,535 — [MariaDB error 1390](https://mariadb.com/docs/server/reference/error-codes/mariadb-error-codes-1300-to-1399/e1390); [MySQL bug #101630](https://bugs.mysql.com/bug.php?id=101630); [go-sql-driver issue #730](https://github.com/go-sql-driver/mysql/issues/730)
- `INSERT IGNORE` ignores duplicate-key errors but also downgrades other errors, such as data conversion and truncation, to warnings — [MySQL INSERT](https://dev.mysql.com/doc/refman/8.4/en/insert.html)
- `INSERT ... ON DUPLICATE KEY UPDATE`: `VALUES()` in the UPDATE clause has been deprecated since 8.0.20 in favour of row aliases (`INSERT ... AS new ... UPDATE c = new.c`) — [MySQL INSERT ... ON DUPLICATE KEY UPDATE](https://dev.mysql.com/doc/refman/8.4/en/insert-on-duplicate.html). Duplicate-entry error number: 1062 `ER_DUP_ENTRY` — [MySQL server error reference](https://dev.mysql.com/doc/mysql-errors/8.4/en/server-error-reference.html)
- MySQL's native `JSON` type is stored in an optimized binary format — [MySQL JSON type](https://dev.mysql.com/doc/refman/8.4/en/json.html). In MariaDB, `JSON` is an alias for `LONGTEXT` with a `JSON_VALID` check — [MariaDB JSON data type](https://mariadb.com/kb/en/json-data-type/)

**MongoDB** (`go.mongodb.org/mongo-driver/v2`)
- pkg.go.dev showed **v2.10.2 (Dec 10, 2026)** with a "not latest" banner. In v2, `mongo.Connect(opts ...*options.ClientOptions)` takes no ctx — [pkg.go.dev mongo-driver/v2/mongo](https://pkg.go.dev/go.mongodb.org/mongo-driver/v2/mongo)
- Collection-level methods:
  - `Collection.InsertMany(ctx, documents, opts...) (*InsertManyResult, error)`
  - `Collection.BulkWrite(ctx, []WriteModel, opts...)` with `NewInsertOneModel`, and `UpdateOneModel` / `ReplaceOneModel` with `.SetUpsert(true)`
  - `mongo.BulkWriteException` (methods `HasErrorCode`, `ErrorCodes`, …)
  - `mongo.IsDuplicateKeyError(err) bool`

  The client-level `Client.BulkWrite(ctx, []ClientBulkWrite)` returns `ClientBulkWriteException` — [pkg.go.dev mongo-driver/v2/mongo](https://pkg.go.dev/go.mongodb.org/mongo-driver/v2/mongo). Options in v2 use builders, for example `options.InsertMany().SetOrdered(false)` — [pkg.go.dev mongo/options v2](https://pkg.go.dev/go.mongodb.org/mongo-driver/v2/mongo/options)
- With `ordered: false`, "if an insert fails, the server continues inserting records". Duplicates come back as `BulkWriteError.writeErrors[]` with `code: 11000` and an index, while `insertedCount` reflects the successes. Drivers split batches at `maxWriteBatchSize` = 100,000 — [MongoDB insertMany](https://www.mongodb.com/docs/manual/reference/method/db.collection.insertMany/). The per-document limit is 16 MiB BSON — [MongoDB limits](https://www.mongodb.com/docs/manual/reference/limits/)
- The server `bulkWrite` command behind client-level bulk write is new in MongoDB 8.0 — [MongoDB bulkWrite command](https://www.mongodb.com/docs/manual/reference/command/bulkWrite/)

### Inferences
- **PostgreSQL batch of 256 spans:**
  - A single multi-row `INSERT ... ON CONFLICT (span_id) DO NOTHING` (256 rows × ~25 columns ≈ 6,400 params) fits well under 65,535.
  - `INSERT ... SELECT * FROM unnest($1::text[], $2::...) ON CONFLICT DO NOTHING` uses one parameter per column, regardless of row count.
  - `CopyFrom` + staging only pays off at much larger batches.
  - With `pgx.Batch`, one poisoned row aborts the whole implicit transaction. That matters for the retry and dead-letter policy.
- **MySQL:** prefer `ON DUPLICATE KEY UPDATE span_id = span_id` over `INSERT IGNORE`, so that non-duplicate errors (truncation) are not silently swallowed. With `interpolateParams=true`, the 65,535 prepared-statement cap no longer applies, but `max_allowed_packet` does.
- **MongoDB:** using `span_id` as `_id` gives idempotency for free. After an unordered `InsertMany`, success means "the error is nil, or every write error is code 11000". `mongo.IsDuplicateKeyError` alone does not show that no other error types occurred.
- **JSON columns:** `jsonb` (Postgres) and `JSON` (MySQL 8) both validate on write and allow querying. MariaDB `JSON` is text, so DDL should not assume binary JSON semantics there.

### Gaps
- Not checked: the exact latest patch versions for pgx, go-sql-driver/mysql and mongo-driver v2 (all pages showed "not latest" banners), and the end-of-life date of mongo-driver v1.
- Not found: a pgx-maintainer statement on the recommended idempotent bulk path, or benchmarks comparing multi-row INSERT, `unnest`, `Batch` and `CopyFrom` on pgx 5.13.

---

## B4. Circuit breaker and retry libraries: sony/gobreaker v2, cenkalti/backoff (v4, v5, now v7)

### Takeaway
`sony/gobreaker/v2` is a generic `CircuitBreaker[T]`. It trips by default after more than 5 consecutive failures, stays open for 60 s, and supports a rolling window and a distributed breaker. `cenkalti/backoff`'s default branch is now **v7** (import `github.com/cenkalti/backoff/v7`); v5 introduced the generic `Retry[T](ctx, op, opts...)` API. Both are small, but a hand-rolled breaker and backoff is about 50–100 lines, and OTel's BSP itself does no retries.

### Cited Findings
**sony/gobreaker v2**
- pkg.go.dev showed **v2.4.0 (Jan 1, 2026)** with a "not latest" banner, MIT. Constructor `NewCircuitBreaker[T any](st Settings) *CircuitBreaker[T]`; `Execute(func() (T, error)) (T, error)` treats panics as errors and re-raises them — [pkg.go.dev sony/gobreaker/v2](https://pkg.go.dev/github.com/sony/gobreaker/v2)
- `Settings` fields:
  - `Name`, `MaxRequests` (half-open probes; 0 means 1), `Interval` (closed-state count reset; ≤0 means never)
  - `BucketPeriod` (rolling window), `Timeout` (open → half-open, default 60 s)
  - `ReadyToTrip(Counts) bool` (default `ConsecutiveFailures > 5`), `OnStateChange`, `IsSuccessful`, `IsExcluded`

  `Counts{Requests, TotalSuccesses, TotalFailures, TotalExclusions, ConsecutiveSuccesses, ConsecutiveFailures}`. States are `StateClosed/HalfOpen/Open`. Errors: `ErrOpenState`, `ErrTooManyRequests` — [pkg.go.dev sony/gobreaker/v2](https://pkg.go.dev/github.com/sony/gobreaker/v2)
- `NewTwoStepCircuitBreaker[T]` provides `Allow() (done func(err error), err error)`. `NewDistributedCircuitBreaker[T](SharedDataStore, Settings)` (v2.1.0+) shares state via `Lock/Unlock/GetData/SetData` — [pkg.go.dev sony/gobreaker/v2](https://pkg.go.dev/github.com/sony/gobreaker/v2)

**cenkalti/backoff**
- The README and default branch are **v7**: "Note the `/v7` at the end of the import path". The v7 API exposes `Retry` with `WithBackOff`, `WithMaxTries`, `WithMaxElapsedTime`, `WithNotify`, plus `Permanent`, `RetryError` and `AsRetryError`. It is not archived, has about 4.1k stars, and the author wants it "as small as possible" — [github.com/cenkalti/backoff](https://github.com/cenkalti/backoff)
- v5 (pkg.go.dev showed **v5.0.3, Jul 23, 2025**) has `func Retry[T any](ctx context.Context, operation Operation[T], opts ...RetryOption) (T, error)`. Options: `WithBackOff`, `WithMaxElapsedTime`, `WithMaxTries`, `WithNotify`. `ExponentialBackOff` defaults: `InitialInterval` 500 ms, `RandomizationFactor` 0.5, `Multiplier` 1.5, `MaxInterval` 60 s; `DefaultMaxElapsedTime` 15 min. `Permanent(err)` stops retrying; `RetryAfter(seconds)` sets the next delay. pkg.go.dev notes "the highest tagged major version is v7" — [pkg.go.dev cenkalti/backoff/v5](https://pkg.go.dev/github.com/cenkalti/backoff/v5)
- v4 API (legacy): non-generic `backoff.Retry(operation func() error, b BackOff) error`, `backoff.WithContext(b, ctx)`, `backoff.WithMaxRetries(b, n)` — [pkg.go.dev cenkalti/backoff/v4](https://pkg.go.dev/github.com/cenkalti/backoff/v4)

### Inferences
- With three majors in circulation (v4 is widely pinned transitively; v5 and v7 are current), an SDK that imports backoff can cause duplicate-major dependencies in users' builds. That argues for hand-rolling jittered exponential backoff (a few lines) in the dependency-light core.
- `gobreaker` v2's `IsExcluded` maps well onto "don't count context-cancelled exports as failures". `ReadyToTrip` plus `Timeout` reproduces a Python consecutive-failure breaker. Adopting it still adds a dependency to the core.
- Retry and breaker belong around `store.Write(ctx, batch)` in the worker goroutine. The request path never waits on them.

### Gaps
- Not obtained: the v6 and v7 release dates, and a changelog of breaking changes between backoff v5 → v6 → v7.
- Not confirmed: the latest gobreaker v2 patch beyond v2.4.0.

---

## B5. Embedding the price table (`go:embed`) and decimal vs float64 for cost

### Takeaway
`//go:embed prices.json` into a `[]byte` or `embed.FS` compiles the table into the binary. The file must live inside the Go package's module and directory tree, so it cannot be referenced from `sdk/python/`. For money, `shopspring/decimal` (v1.6.0) is the de-facto choice. Integer micro-units and high-performance alternatives such as `govalues/decimal` also exist.

### Cited Findings
- `//go:embed` applies to a variable of type string, `[]byte` or `embed.FS`. Rules:
  - "Patterns may not contain '.' or '..' or empty path elements"
  - "Patterns must not match files outside the package's module"
  - directories containing a `go.mod` are excluded
  - when a pattern names a directory, files whose names start with `.` or `_` are excluded unless the pattern is prefixed `all:`

  The directive must immediately precede the var declaration, and string/`[]byte` vars need `import _ "embed"` — [pkg.go.dev embed](https://pkg.go.dev/embed)
- `github.com/shopspring/decimal`:
  - pkg.go.dev showed **v1.6.0 (Oct 18, 2026)** with a "not latest" banner, MIT.
  - The README explains that float64 "can't represent numbers such as 0.1 exactly".
  - API: `NewFromString`, `RequireFromString`, `NewFromFloat`, `Add`, `Mul`, `Div`, `Round`, `StringFixed`.
  - `DivisionPrecision` defaults to 16; changing it at runtime while other goroutines use the package is a data race.
  - Implements `MarshalJSON` (quoted string by default), `sql.Scanner` / `driver.Valuer`, `NullDecimal`, and BSON Decimal128.
  - Listed alternatives: `cockroachdb/apd`, `alpacahq/alpacadecimal`, `govalues/decimal` (zero-alloc, 19 digits), `quagmt/udecimal`.

  — [pkg.go.dev shopspring/decimal](https://pkg.go.dev/github.com/shopspring/decimal)
- `github.com/jackc/pgx-shopspring-decimal` registers shopspring `decimal.Decimal` with pgx's type map for `numeric` columns — [pgx-shopspring-decimal](https://github.com/jackc/pgx-shopspring-decimal)

### Inferences
- In a monorepo, one source of truth for `prices.json` needs either a copy step (`go generate` or CI) into `sdk/go/...`, or a move to a shared location that both SDKs read at build time. `go:embed` cannot reach `../python/...`.
- Embedding gives offline, version-pinned pricing. A runtime override (`LoadPrices(io.Reader)` or an env path) would mirror the Python behaviour if it allows overrides.
- Cost options:
  - `shopspring/decimal`: correct, but allocates per operation, which is acceptable in the worker.
  - `int64` micro- or nano-USD: zero-alloc and maps to `BIGINT`, but needs care with per-million-token prices.
  - `float64`: matches Python if the Python SDK uses float, but drifts when summed.
- Store cost as `NUMERIC(p,s)` in Postgres and `DECIMAL(p,s)` in MySQL, plus Mongo `Decimal128` (shopspring supports BSON).

### Gaps
- Unknown: whether the Python `prices.json` uses float or string numbers. That determines whether a lossless decimal parse is possible.
- Not verified: the latest `pgx-shopspring-decimal` version.

---

## B6. Structuring the SDK: dependency-free core with optional stores (one module vs sub-modules)

### Takeaway
Go's official guidance defaults to one module per repo or subtree. It endorses multiple modules when parts "should be versioned independently". Major Go observability projects use separate modules per heavy integration, so that `go get` of the core does not pull in DB drivers: OTel Go for exporters, testcontainers-go for `modules/*`, Traceloop for `traceloop-sdk` and `semconv-ai`. The cost is per-module tags, release coordination and `go.work` for local development.

### Cited Findings
- "Designing your repository so that it hosts a single module at its root directory will help keep maintenance simpler… However… you can instead maintain a collection of modules." Publish a module separately "when the code should be versioned independently". Each module root needs its own `go.mod`, and tags must be prefixed with the subdirectory (e.g. `module1/v1.2.3`) — [go.dev: Managing module source](https://go.dev/doc/modules/managing-source)
- A directory containing its own `go.mod` is a separate module and is excluded from the parent module's packages. `go:embed` also skips such directories — [go.dev/ref/mod](https://go.dev/ref/mod); [pkg.go.dev embed](https://pkg.go.dev/embed)
- `go.work` lists local module directories (`use ./sdk/go ./sdk/go/stores/postgres`) so they build together without `replace`. "It is generally inadvisable to commit go.work files into version control systems." `GOWORK=off` forces single-module mode — [go.dev/ref/mod: workspaces](https://go.dev/ref/mod)
- With module graph pruning (go ≥ 1.17 in `go.mod`), the module graph includes only the immediate requirements of other go ≥ 1.17 dependencies — [go.dev/ref/mod: graph pruning](https://go.dev/ref/mod#graph-pruning)
- Prior art for multi-module repos:
  - OTel Go: `versions.yaml` module sets — [opentelemetry-go versions.yaml](https://github.com/open-telemetry/opentelemetry-go/blob/main/versions.yaml)
  - testcontainers-go: `github.com/testcontainers/testcontainers-go/modules/postgres` is versioned on its own (v0.45.0) — [pkg.go.dev testcontainers postgres](https://pkg.go.dev/github.com/testcontainers/testcontainers-go/modules/postgres)
  - Traceloop: `traceloop-sdk` + `semconv-ai` + `go.work` — [go-openllmetry](https://github.com/traceloop/go-openllmetry)
- `go` is a reserved keyword, so a package cannot be named `go`, although an import path may end in `/go`. `cloud.google.com/go` is a module whose root package is named `cloud` — [Go spec: keywords](https://go.dev/ref/spec#Keywords); [pkg.go.dev cloud.google.com/go](https://pkg.go.dev/cloud.google.com/go)

### Inferences
- **Option 1: one module `.../sdk/go`** with `stores/postgres`, `stores/mysql`, `stores/mongo` as packages.
  - Users' binaries link only the imported packages.
  - However, the SDK's `go.mod` requires pgx, the mysql driver and mongo-driver v2 (plus their transitive deps such as `x/crypto` and `snappy`). These enter every consumer's module graph and `go.sum`, raise the minimum `go` directive to the maximum of all drivers (pgx and mysql need Go 1.25+), and drag in security advisories via `govulncheck`.
  - It is simpler to release: one tag.
- **Option 2: core module `sdk/go` (stdlib-only or near) plus sub-modules `sdk/go/stores/postgres` etc.**, each with its own `go.mod` and its own tags (`sdk/go/stores/postgres/v0.1.0`).
  - The core's `go.sum` stays clean, and each store can bump its driver independently.
  - Costs: N tags per release; a sub-module must `require` a *tagged* core version (or a pseudo-version) when published; and local development needs `go.work` or `replace`, which must not leak into tagged `go.mod`.
- JSONL and in-memory stores have no external deps, so they can live in the core in either option. The CLI (DDL print/apply) needs the drivers, so it would be its own module (or `cmd/` inside a store module).
- The module path will likely be `github.com/<org>/<repo>/sdk/go` with `package llmtrace` (the cloud.google.com/go pattern), so users write `import llmtrace "github.com/<org>/<repo>/sdk/go"`.

### Gaps
- Not verified: the exact behaviour of a consumer's `go mod tidy` and `go.sum` contents when the core is a single module but only the core package is imported (which `go.mod` files and zips are downloaded). An empirical check is recommended.
- Not researched: the release tooling for multi-module tagging (OTel's `multimod`, release-please monorepo mode).

---

## B7. Publishing a Go module from a subdirectory of a private GitHub monorepo

### Takeaway
A module at `sdk/go` is tagged `sdk/go/vX.Y.Z`. Consumers set `GOPRIVATE=github.com/<org>/*` (which implies `GONOPROXY` and `GONOSUMDB`) and give git credentials (SSH `insteadOf`, `.netrc`, or `GOAUTH` from Go 1.24). Private modules never appear on pkg.go.dev. At v2+ the module path gains `/v2`, but the tag prefix stays `sdk/go/`.

### Cited Findings
- "If a module is defined in a subdirectory within the repository… each tag name must be prefixed with the module subdirectory, followed by a slash." Example: `golang.org/x/tools/gopls` is tagged `gopls/v0.4.0` — [go.dev/ref/mod: mapping versions to commits](https://go.dev/ref/mod#vcs-version)
- The module subdirectory "is the part of the module path that names the directory, **not including the major version suffix**. This also serves as a prefix for semantic version tags." So `github.com/org/repo/sdk/go/v2` living in `sdk/go` is tagged `sdk/go/v2.0.0` — [go.dev/ref/mod](https://go.dev/ref/mod)
- From v2 the module path "must end with a major version suffix like /v2". Suffixes are not allowed at v0 and v1. The `/v2` module may live in `/sub` or `/sub/v2` — [go.dev/ref/mod: major version suffixes](https://go.dev/ref/mod#major-version-suffixes)
- "GOPRIVATE acts as a default for GONOPROXY and GONOSUMDB." Matching modules are fetched directly from VCS, regardless of `GOPROXY`, and skip the checksum DB. Example: `GOPRIVATE=*.corp.example.com` — [go.dev/ref/mod: private modules](https://go.dev/ref/mod#private-modules)
- The checksum database "cannot compute checksums for non-public modules", and the go command "does transmit the full module path being requested". The remedy is `GONOSUMDB` or `GOSUMDB=off` — [go.dev/ref/mod](https://go.dev/ref/mod)
- **Auth:**
  - From Go 1.24, `GOAUTH` can use `.netrc`, `git credential fill`, or a custom command (`go help goauth`). Credentials apply only to HTTPS requests.
  - `.netrc` is read from `$NETRC` or `$HOME/.netrc` (`%USERPROFILE%\_netrc` on Windows).
  - For GitHub the go command assumes `https://`, and GitHub answers `?go-get=1` for all repos.

  — [go.dev/ref/mod](https://go.dev/ref/mod)
- For SSH, rewrite `https://github.com/` to `git@github.com:` with `git config url."git@github.com:".insteadOf "https://github.com/"` — [Go FAQ: git over HTTPS](https://go.dev/doc/faq#git_https)
- pkg.go.dev builds documentation from modules fetched through the public proxy (`proxy.golang.org`), so private modules are not shown — [pkg.go.dev about](https://pkg.go.dev/about). Teams can run `golang.org/x/pkgsite/cmd/pkgsite` locally to browse private docs — [pkgsite cmd](https://pkg.go.dev/golang.org/x/pkgsite/cmd/pkgsite)

### Inferences
- The release tag for the core is `sdk/go/v0.1.0`. With sub-modules, add `sdk/go/stores/postgres/v0.1.0` and so on. Existing Python tags (for example `v1.2.0` or `python/v…`) do not collide, because Go only considers tags with the `sdk/go/` prefix for that module.
- Laravel Go apps consuming the SDK need `GOPRIVATE` plus git credentials in developer machines, CI and Docker builds. A common approach is `go mod download` with a mounted secret or `GOAUTH`, or vendoring. A public mirror repo is the only way to get pkg.go.dev visibility.
- Staying at v0.x during the Laravel Go beta avoids `/v2` path churn. v0 allows breaking changes without a path change.

### Gaps
- Not covered: GitHub-specific limitations for fine-grained PATs when used with `GOAUTH=git`, and the GitHub Actions setup for private module fetch.

---

## B8. Testing: testcontainers-go integration tests and `go test -race` for the exporter

### Takeaway
`testcontainers-go` (modules at v0.45.0, Nov 2026) gives `postgres.Run`, `mysql.Run` and `mongodb.Run` with real containers, snapshot and restore, and `TerminateContainer`. The exporter's concurrency should be tested with:
- `go test -race`,
- `testing/synctest` (GA in Go 1.25) for deterministic ticker and timeout tests, and
- `goleak` to prove `Shutdown` stops all goroutines.

### Cited Findings
- `github.com/testcontainers/testcontainers-go/modules/postgres` showed **v0.45.0 (Nov 5, 2026)** with a "not latest" banner.
  - `func Run(ctx, img string, opts ...testcontainers.ContainerCustomizer) (*PostgresContainer, error)`
  - options: `WithDatabase`, `WithUsername`, `WithPassword`, `WithInitScripts` / `WithOrderedInitScripts`, `WithConfigFile`, `WithSSLCert`, `BasicWaitStrategies()`, `WithSQLDriver("pgx")`
  - `Snapshot(ctx)` / `Restore(ctx)` (template DB), `ConnectionString(ctx, "sslmode=disable")`, `testcontainers.TerminateContainer(c)`
  - `RunContainer` is "Deprecated: use Run instead"
  - on Mac/Windows, Docker or Rancher Desktop must expose a port proxy that `BasicWaitStrategies` relies on

  — [pkg.go.dev testcontainers postgres](https://pkg.go.dev/github.com/testcontainers/testcontainers-go/modules/postgres)
- Sibling modules exist for MySQL and MongoDB — [pkg.go.dev testcontainers mysql](https://pkg.go.dev/github.com/testcontainers/testcontainers-go/modules/mysql); [pkg.go.dev testcontainers mongodb](https://pkg.go.dev/github.com/testcontainers/testcontainers-go/modules/mongodb)
- The race detector is enabled with `-race`. Typical overhead is memory 5–10x and execution time 2–20x. It only finds races on code paths actually executed — [Go race detector](https://go.dev/doc/articles/race_detector)
- `testing/synctest` became generally available in Go 1.25 after an experiment in 1.24. `synctest.Test(t, func(t *testing.T){...})` runs code in a "bubble" with a fake clock, so `time.Ticker`/`Timer`-based logic runs instantly and deterministically, and `synctest.Wait()` blocks until the bubble's goroutines are durably blocked — [Go 1.25 release notes](https://go.dev/doc/go1.25); [Go blog: testing time](https://go.dev/blog/testing-time)
- `go.uber.org/goleak` (`goleak.VerifyNone(t)`, `goleak.VerifyTestMain(m)`) fails tests that leave goroutines running — [uber-go/goleak](https://github.com/uber-go/goleak)

### Inferences
- **Test matrix mapping the Python suite:**
  1. Unit-test the queue and drop counter under `-race` with `b.RunParallel` and many producer goroutines.
  2. Run the 1 s / 256 batching, `Flush(ctx)` and `Shutdown(ctx)`-deadline behaviour inside `synctest` (no real sleeps).
  3. Run idempotency tests against real Postgres 14+, MySQL 8 and Mongo containers: insert the same batch twice and assert the row count.
  4. Run breaker and backoff tests with a fake store that fails N times.
- testcontainers tests need Docker in CI. Gate them behind a build tag or `testing.Short()` so `go test ./...` stays fast in the core module.
- With the sub-module layout (B6), each store module carries its own testcontainers dependency, so the core module's `go.sum` stays free of the Docker client.

### Gaps
- Not fetched: the mysql and mongodb module pages for exact versions and option names (for example `mysql.WithDatabase`, `mongodb.WithReplicaSet`). Their existence is inferred from the module layout and the linked pkg.go.dev paths.
- Not covered: testcontainers-go's minimum Go version, and Ryuk (reaper) behaviour in rootless or CI Docker.
