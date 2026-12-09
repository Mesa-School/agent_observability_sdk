# Instrumentation (Capture) Layer and Cost Calculation for a Custom LLM/Agent Tracing SDK (state as of Dec 2026)

Scope: how to intercept LLM calls from provider SDKs (Python + Node/TS) to capture request, response, tokens, latency, errors and cost, and how to compute cost accurately. All sources were fetched 2026-12-08. Where a source shows that something changed recently, that is called out. Model names that appear below (e.g., Claude Opus 5.5, gpt-6.2-sol, Gemini 3.1 Pro) are only examples taken from the live pricing pages.

---

## 1. Interception techniques and their trade-offs (wrapper, decorator, monkey-patch, HTTP-level, gateway)

### Takeaway
Mature tools combine several techniques. Explicit per-client wrappers (LangSmith `wrap_openai`) and decorators (`@traceable`, `@observe`) capture app-level structure. Global monkey-patching (OpenLLMetry and OpenInference, using `wrapt` in Python and `require-in-the-middle`/`import-in-the-middle` in Node) gives zero-code auto-instrumentation. HTTP-level hooks are provider-agnostic but lose SDK semantics and must re-parse SSE. Gateways (Helicone proxy, LiteLLM proxy, Portkey) put a network hop and a dependency into the request path, which async/in-process logging avoids. The patch point matters: patching resource methods (`Completions.create`) gives one span per logical call. Patching the low-level `OpenAI.request` catches every endpoint but has to infer semantics from the path.

### Cited Findings

**(1) Explicit client wrapper**
- LangSmith's `wrap_openai` mutates the client instance it is given and returns the same object. It replaces methods by assigning attributes on that instance, e.g. `client.responses.create = _get_wrapper(...)`. It does not patch the OpenAI classes, so only that client instance is affected. — [langsmith-sdk wrappers/_openai.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/wrappers/_openai.py)
- Methods wrapped: always `chat.completions.create` and `completions.create`. If present: `beta.chat.completions.parse`, `chat.completions.parse`, `responses.create`, `responses.parse`. `with_raw_response` is not wrapped directly; output processors call `.parse()` on an `APIResponse`-style object. — [langsmith-sdk _openai.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/wrappers/_openai.py)
- On each call the wrapper builds a `traceable` decorator with `run_type="llm"`, a run name (`ChatOpenAI`/`OpenAI`, or Azure variants when `AzureOpenAI` is detected), `process_inputs`, and `process_outputs`, then calls `decorator(original)(*args, **kwargs)`. Async originals get an async wrapper. — [langsmith-sdk _openai.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/wrappers/_openai.py)
- The wrapper records invocation metadata: `ls_provider` (`openai`/`azure`), `ls_model_type`, `ls_model_name`, `ls_temperature`, `ls_max_tokens` (falling back across `max_tokens`, `max_completion_tokens`, `max_output_tokens`), `ls_stop`, and `ls_invocation_params` (allowlisted keys only, with `NotGiven`/`Omit` sentinels stripped). — [langsmith-sdk _openai.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/wrappers/_openai.py)

**(2) Decorators / higher-order functions**
- Langfuse Python exposes `@observe(as_type="generation")` plus `langfuse.update_current_generation(...)`, and the context manager `start_as_current_observation(as_type="generation", ...)` with `generation.update(usage_details=..., cost_details=...)`. Langfuse JS/TS exposes `startObservation(..., { asType: "generation" })`, `startActiveObservation`, `observe`, and `updateActiveObservation`. — [Langfuse token & cost tracking](https://langfuse.com/docs/observability/features/token-and-cost-tracking)

**(3) Monkey-patching provider SDKs (auto-instrumentation)**
- OpenLLMetry's `OpenAIInstrumentor` subclasses OTel `BaseInstrumentor`. `instrumentation_dependencies()` returns `("openai >= 0.27.0",)`. `_instrument`/`_uninstrument` branch on `is_openai_v1()` and delegate to `OpenAIV1Instrumentor` or `OpenAIV0Instrumentor`. — [openllmetry openai/__init__.py](https://github.com/traceloop/openllmetry/blob/main/packages/opentelemetry-instrumentation-openai/opentelemetry/instrumentation/openai/__init__.py)
- OpenLLMetry v1 makes seven unconditional `wrap_function_wrapper` calls: `openai.resources.chat.completions` `Completions.create`/`AsyncCompletions.create`, `openai.resources.completions` `Completions.create`/`AsyncCompletions.create`, `openai.resources.embeddings` `Embeddings.create`/`AsyncEmbeddings.create`, and `openai.resources.images` `Images.generate`. Sync and async methods get separate wrapper factories (`chat_wrapper` vs `achat_wrapper`). — [openllmetry openai/v1/__init__.py](https://github.com/traceloop/openllmetry/blob/main/packages/opentelemetry-instrumentation-openai/opentelemetry/instrumentation/openai/v1/__init__.py)
- Optional surfaces are patched through `self._try_wrap`, which catches `AttributeError`/`ModuleNotFoundError` so patches are skipped silently when an SDK version lacks the attribute: `Completions.parse`, `beta.assistants`, `beta.threads.runs` (`create`, `retrieve`, `create_and_stream`), `responses` (`Responses.create/retrieve/parse/cancel` + Async), `beta.realtime` `Realtime.connect`/`AsyncRealtime.connect`. Unwrapping is asymmetric: the `try` around unwraps catches only `ImportError` and omits `Completions.parse`. This shows how easily patch/unpatch logic drifts. — [openllmetry openai/v1/__init__.py](https://github.com/traceloop/openllmetry/blob/main/packages/opentelemetry-instrumentation-openai/opentelemetry/instrumentation/openai/v1/__init__.py)
- OpenInference's OpenAI instrumentor patches at a lower level. It wraps the base client's `OpenAI.request` and `AsyncOpenAI.request` (`wrap_function_wrapper(_MODULE, "OpenAI.request", _Request(tracer=tracer, openai=openai), ...)`). It saves `self._original_request = openai.OpenAI.request` and restores it in `_uninstrument`, and it accepts a `TraceConfig` (asserted `isinstance(config, TraceConfig)`), which is passed to an `OITracer`. — [openinference openai __init__.py](https://github.com/Arize-ai/openinference/blob/main/python/instrumentation/openinference-instrumentation-openai/src/openinference/instrumentation/openai/__init__.py)
- Node CommonJS: `require-in-the-middle` hooks `require` (and `process.getBuiltinModule()`, added in Node v22.3.0). API: `new Hook([modules][, options], onrequire)`. `onrequire(exports, name, basedir)` runs the first time a module is required, and its return value is what `require` returns. `internals: true` also fires for files inside a module. `hook.unhook()` removes it. — [require-in-the-middle README](https://github.com/elastic/require-in-the-middle)
- Node ESM: `import-in-the-middle` is "a module loading interceptor inspired by" require-in-the-middle "but specifically for ESM modules". It registers through `module.register('import-in-the-middle/hook.mjs', import.meta.url)` run via `--import` (the `--loader` flag is deprecated), or in-thread through `module.registerHooks()` (`import-in-the-middle/register-hooks.mjs`; Node 22.15.0/24.0.0+, with the fix in 22.22.3/24.11.1/25.1.0/26.0.0). API: `Hook(['pkg'], (exported, name, baseDir) => {...})`. — [import-in-the-middle README](https://github.com/nodejs/import-in-the-middle)
- import-in-the-middle limitations: "You cannot add new exports, only modify existing ones". Dynamically imported modules cannot be altered after they load. Modules loaded via `require` are not affected. Export names must stay stable per URL. `include`/`exclude` are incompatible with `{internals: true}`. TS file interception requires `module.stripTypeScriptTypes()` (22.13+/23.9+/24+). — [import-in-the-middle README](https://github.com/nodejs/import-in-the-middle)

**(4) HTTP-level interception**
- httpx event hooks: `httpx.Client(event_hooks={'request': [log_request], 'response': [log_response]})`. Hooks must be a list of callables. On `AsyncClient` they "MUST be async functions". "Response event hooks are called before determining if the response body should be read or not". To see the body you must call `response.read()` / `await response.aread()` inside the hook. — [HTTPX event hooks](https://www.python-httpx.org/advanced/event-hooks/)
- **Change in 2026:** the openai-python README now documents `http_client=DefaultHttpx2Client(proxy=..., transport=httpx2.HTTPTransport(...))`, `DefaultAsyncHttpx2Client`, and `DefaultAioHttpClient()` for aiohttp, and links an "HTTPX2 migration guide". A Python HTTP-level hook therefore has to target the transport library the SDK actually uses (httpx2 here, not httpx). — [openai-python README](https://github.com/openai/openai-python)
- openai-python defaults: 2 retries (connection errors, 408, 409, 429, ≥500), 10-minute timeout, `with_raw_response` (returns `LegacyAPIResponse`, noted as changing in the next major), `with_streaming_response` context manager, `response._request_id` from `x-request-id`, and `exc.request_id` on `APIStatusError`. "Stream consumption is not retried automatically." — [openai-python README](https://github.com/openai/openai-python)
- openai-node accepts a custom `fetch` (`new OpenAI({ fetch })`) and `fetchOptions` (request-level overrides client-level; for proxies, use an undici `dispatcher` with undici's `fetch`). `.asResponse()` returns the raw `Response` once headers arrive, without consuming the body. `.withResponse()` returns parsed data plus the raw response. Defaults: 2 retries and a 10-minute timeout. At `logLevel: 'debug'`, auth headers are redacted and large bodies are summarized. — [openai-node README](https://github.com/openai/openai-node)

**(5) Proxy / gateway**
- Helicone's comparison marks the proxy integration as having "Propagation Delay" and async logging as not having it. Async logging is "not on the critical path", which gives users "more confidence that if we are going down or if there is a network issue that it will not affect their application". Proxy-only features: bucket cache, retries, custom rate limiting, prompt auto-formatting, plus gateway tools such as "API key management, threat detection, moderations". The async path links to OpenLLMetry. No numeric latency figures are given. — [Helicone proxy vs async](https://docs.helicone.ai/references/proxy-vs-async)
- Some gateways return cost directly. OpenRouter now always includes full usage and `cost` in every response. The `usage: {include: true}` and `stream_options: {include_usage: true}` parameters "are deprecated and have no effect". — [OpenRouter usage accounting](https://openrouter.ai/docs/use-cases/usage-accounting)

### Inferences
- **Recommended layering:** (a) a decorator/context-manager API for agent steps, tools and user functions; (b) opt-in explicit wrappers (`wrap_openai(client)`, `wrapAnthropic(client)`) as the default, because they are deterministic and scoped; (c) optional global auto-instrumentation (`sdk.instrument(["openai","anthropic","google-genai"])`) for zero-code adoption; (d) HTTP-level capture only as a fallback for unsupported SDKs or raw `fetch` users. Avoid making a gateway mandatory. Accept gateway-returned cost (OpenRouter/LiteLLM) when it is present.
- **Patch point:** patch the resource-method level (`Completions.create`, `Messages.create`, `Models.generate_content`). That level sees one logical call, the typed response objects, and the `stream` kwarg. Patching `OpenAI.request` (the OpenInference style) also covers endpoints the instrumentor doesn't know about, but it must dispatch on URL path and cast type. Either way, retries happen *below* the method wrapper (SDK default of 2 retries), so a method-level span covers all attempts. HTTP-level hooks see each attempt separately. Pick one deliberately, or record `retry_count` from the HTTP layer as a span attribute.
- **Double instrumentation risk:** if a user both wraps a client and enables global patching (or a framework like LangChain also traces), the same call produces nested duplicate generations. Use a context-var "suppress" flag set by the outer wrapper and checked by inner wrappers. OTel instrumentations commonly use a suppression context key for this. That convention comes from OTel practice and was not verified in the fetched files.
- **Python monkey-patch skeleton** (wrapt; the wrapper signature `(wrapped, instance, args, kwargs)` is wrapt's standard convention):
  ```python
  from wrapt import wrap_function_wrapper
  def _create_wrapper(wrapped, instance, args, kwargs):
      span = tracer.start_generation(provider="openai", request=kwargs)  # model, params, messages (subject to privacy config)
      t0 = time.perf_counter()
      try:
          resp = wrapped(*args, **kwargs)
      except Exception as e:
          span.end(error=e, latency=time.perf_counter() - t0); raise
      if kwargs.get("stream"):
          return TracedStream(resp, span, t0)  # finalize when exhausted/closed (section 2)
      span.end(response=resp, usage=resp.usage, latency=time.perf_counter() - t0,
               request_id=getattr(resp, "_request_id", None))
      return resp
  wrap_function_wrapper("openai.resources.chat.completions", "Completions.create", _create_wrapper)
  ```
- **Node specifics:** a published SDK must ship both a CJS (`require-in-the-middle`) and an ESM (`import-in-the-middle`, registered via `--import`) path. Bundled apps (Next.js/webpack/esbuild) inline dependencies, so load-time hooks never fire. Explicit wrappers (`wrapOpenAI(new OpenAI())`) or the SDK's `fetch` option are the reliable fallback for these environments. The bundler effect is general Node-instrumentation knowledge, not stated in the READMEs fetched.
- **HTTP-level caveat:** an httpx response hook that calls `response.read()` buffers the whole body, which breaks streaming. The safe HTTP-level design is a custom transport that wraps the response byte stream (tee-style) and parses SSE as bytes flow through.

### Gaps
- Did not fetch OpenLLMetry's Anthropic/Google-GenAI instrumentors or the OTel JS `@opentelemetry/instrumentation-openai`. Exact patched method names there are not verified (likely `anthropic.resources.messages.Messages.create`/`.stream` and `google.genai.models.Models.generate_content`/`generate_content_stream`).
- No primary numbers on gateway latency overhead (Helicone gives none). LiteLLM proxy and Portkey docs were not fetched.
- undici interceptors / `diagnostics_channel`-based fetch instrumentation in Node was not verified this session.

---

## 2. Streaming: capturing output without buffering the user's stream; usage for streams; time-to-first-token

### Takeaway
Wrap the SDK's stream object in a pass-through proxy that yields each chunk to the caller immediately, accumulates a copy (or a reduced state) on the side, timestamps the first content chunk (TTFT), and finalizes the span in a `finally` that runs on exhaustion, early `break`/`close()`, or error. Usage arrives at the end of the stream and differs by provider. OpenAI Chat needs `stream_options.include_usage` and sends usage in a final chunk with empty `choices`. OpenAI Responses puts usage in the `response.completed` event. Anthropic sends input usage in `message_start` and cumulative usage in `message_delta`. If a stream is interrupted, usage may never arrive.

### Cited Findings
- OpenAI Chat `stream_options` fields are `include_usage` and `include_obfuscation`. With `include_usage`, "an extra chunk is streamed just before `data: [DONE]`" carrying usage for the whole request, with `choices` always empty. All other chunks carry `usage: null`. "If the stream is interrupted, this final usage chunk may never arrive." `include_obfuscation` adds random characters to an `obfuscation` field on deltas (on by default) to mitigate side-channel attacks. — [openai-python chat_completion_stream_options_param.py](https://github.com/openai/openai-python/blob/main/src/openai/types/chat/chat_completion_stream_options_param.py)
- LangSmith's wrapper applies a reducer only when `stream=True` (`reduce_fn=reduce_fn if kwargs.get("stream") is True else None`). `_reduce_chat` groups choices by index and concatenates content, function-call and tool-call deltas. `_reduce_response_events` returns the payload of the `response.completed` event. The wrapper does **not** inject `stream_options.include_usage`, so streamed usage is captured only if the caller requested it. — [langsmith-sdk _openai.py](https://github.com/langchain-ai/langsmith-sdk/blob/main/python/langsmith/wrappers/_openai.py)
- For Responses-API streams, usage appears in the terminal `response.completed` or `response.incomplete` event (documented by OpenRouter for its OpenAI-compatible Responses API). — [OpenRouter usage accounting](https://openrouter.ai/docs/use-cases/usage-accounting)
- Anthropic stream event flow: `message_start` (a `Message` with empty `content`), then content blocks (`content_block_start`, `content_block_delta`*, `content_block_stop`), one or more `message_delta`, and `message_stop`. `ping` events can appear anywhere. Some blocks arrive whole with no deltas (`redacted_thinking`, server tool results like `web_search_tool_result`, `fallback` blocks). — [Claude streaming docs](https://platform.claude.com/docs/en/build-with-claude/streaming)
- "The token counts shown in the `usage` field of the `message_delta` event are *cumulative*." Example: `message_start` has `"usage": {"input_tokens": 25, "output_tokens": 1}`, and the final `message_delta` has `"usage": {"output_tokens": 15}`. With server tools, the final `message_delta` carries full usage: `{"input_tokens":10682,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":510,"server_tool_use":{"web_search_requests":1}}`. One documented example (extended thinking) shows `message_start`/`message_delta` with **no** `usage` at all, so the parser must tolerate missing usage. — [Claude streaming docs](https://platform.claude.com/docs/en/build-with-claude/streaming)
- Anthropic delta types: `text_delta`, `input_json_delta` (tool input streamed as `partial_json` string fragments, e.g. `"{\"location\":"`, `" \"San"`...), `thinking_delta`, `signature_delta`. — [Claude streaming docs](https://platform.claude.com/docs/en/build-with-claude/streaming)
- Mid-stream errors arrive as `event: error` with e.g. `{"type": "error", "error": {"type": "overloaded_error", "message": "Overloaded"}}` (which corresponds to HTTP 529 when not streaming). With the SDK, "your code doesn't receive this event. The SDK ends the stream, and the code that reads the stream gets an error instead." — [Claude streaming docs](https://platform.claude.com/docs/en/build-with-claude/streaming)
- SDK accumulation helpers: Python `stream.get_final_message()` / `stream.text_stream`; TypeScript `stream.finalMessage()`. A `message_start` may carry an `input_transformations` array under a beta header, and after a mid-stream server-side fallback the final `message_delta` carries it again with the serving model's entries. So the model that actually served the request can change mid-stream. — [Claude streaming docs](https://platform.claude.com/docs/en/build-with-claude/streaming)
- OTel GenAI conventions define the span attribute `gen_ai.response.time_to_first_chunk` (double, seconds, Recommended for streaming) and the metrics `gen_ai.client.inference.time_to_first_chunk` (histogram, seconds; streaming only, recorded only when a chunk is received) and `gen_ai.client.inference.time_per_output_chunk`, plus `gen_ai.request.stream` (conditionally required). — [OTel GenAI client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md)
- Vercel AI SDK legacy telemetry records `ai.response.msToFirstChunk`, `ai.response.msToFinish`, `ai.response.avgCompletionTokensPerSecond` and `ai.stream.firstChunk`/`ai.stream.finish` events. The GenAI-semconv integration records `gen_ai.client.operation.time_to_first_chunk` and `gen_ai.client.operation.time_per_output_chunk` (seconds). — [AI SDK telemetry](https://ai-sdk.dev/docs/ai-sdk-core/telemetry)
- openai-node streams are consumed with `for await (const event of stream)` and cancelled via an `AbortSignal` in `signal` ("including while its response body is being read"). openai-python streams via `stream=True` iteration, and `with_streaming_response` must be used as a context manager "so the response is reliably closed". — [openai-node README](https://github.com/openai/openai-node); [openai-python README](https://github.com/openai/openai-python)

### Inferences
- **Do not return a bare generator.** SDK stream objects have their own API: Python `Stream` has `.close()`, context-manager support and `.response`. Anthropic's `MessageStream` has `text_stream` and `get_final_message()`. openai-node's `Stream` has a `controller`. Return a proxy that preserves that API and overrides only iteration. In Python, use `wrapt.ObjectProxy` (store state in `_self_*` attributes per wrapt convention). In TS, use a subclass or `Proxy` that overrides `[Symbol.asyncIterator]`.
  ```python
  class TracedStream(wrapt.ObjectProxy):
      def __init__(self, stream, span, t0):
          super().__init__(stream); self._self_span, self._self_t0 = span, t0
          self._self_acc, self._self_first, self._self_done = Accumulator(), True, False
      def __iter__(self):
          try:
              for chunk in self.__wrapped__:
                  if self._self_first and has_content(chunk):
                      self._self_span.set("ttft_s", time.perf_counter() - self._self_t0); self._self_first = False
                  self._self_acc.add(chunk)   # O(1) per chunk; no copy of user's iterator
                  yield chunk
          except BaseException as e:          # includes GeneratorExit on early break
              self._self_span.set_error(e) if not isinstance(e, GeneratorExit) else None
              raise
          finally:
              self._finalize()                 # idempotent: usage from last chunk / message_delta, end span
      def __exit__(self, *a):
          try: return self.__wrapped__.__exit__(*a)
          finally: self._finalize()
  ```
  ```ts
  async function* traced<T>(src: AsyncIterable<T>, span: Span, t0: number) {
    let first = true;
    try {
      for await (const c of src) {
        if (first && hasContent(c)) { span.set('ttft_ms', performance.now() - t0); first = false; }
        acc.add(c); yield c;
      }
    } catch (e) { span.error(e); throw e; }
    finally { span.finalize(acc); }   // runs on break/return() too
  }
  ```
- **Never buffer before yielding.** Accumulate deltas (text fragments, tool-call `partial_json` fragments keyed by block/choice index) in the side accumulator. Join them only at finalize. For Responses/Anthropic, prefer the authoritative terminal event (`response.completed` / final `message_delta` usage), which avoids re-deriving usage.
- **Injecting `stream_options.include_usage`:** it gives you usage for OpenAI Chat streams, but it changes what the user sees: an extra chunk with empty `choices` arrives, and user code that indexes `choices[0]` can crash. Options: (a) do not inject and record "usage_missing" (the LangSmith approach); (b) inject and swallow the extra chunk in the proxy only if the user didn't ask for it. If the stream is interrupted or abandoned, usage may be absent. The SDK should then mark the cost as `estimated` or `unknown` rather than tokenizing locally (see section 5 on tokenizer drift).
- **TTFT definition:** measure from just before the SDK call to the first chunk that contains a content/tool/thinking delta, not to `message_start`/`ping`/role-only chunks. Also record total latency and output tokens/sec (`output_tokens / (t_end - t_first)`).
- **Abandoned streams:** if the user never exhausts or closes the stream, `finally` never runs. Use a weakref finalizer (Python) or `FinalizationRegistry` (JS) as a backstop to end the span with status `incomplete`.

### Gaps
- Gemini streaming: the fetched API reference does not say whether `usageMetadata` appears on every `streamGenerateContent` chunk or only the last one. Not verified this session.
- OpenAI Chat streaming with `n>1` and parallel tool calls: chunk index semantics were not re-verified beyond LangSmith's grouping by `index`.
- openai-node `Stream.tee()` / `toReadableStream()` are not documented in the current README, so whether they remain public API was not confirmed.

---

## 3. Agent and tool-call tracing: nesting spans, context propagation, concurrency, frameworks

### Takeaway
Use one "current span" context variable (Python `contextvars.ContextVar`, Node `AsyncLocalStorage`) so every LLM/tool span automatically parents to the enclosing agent/step span. Both runtimes copy or propagate context into concurrent tasks (`asyncio` Tasks copy context at creation; `AsyncLocalStorage` follows promise chains), so `asyncio.gather`/`Promise.all` children parent correctly as long as spans are entered with `run()`/scoped context managers rather than mutated globally. Frameworks expose native hooks. The OpenAI Agents SDK has `TracingProcessor`. The Vercel AI SDK now has a `Telemetry` integration interface plus GenAI-semconv OTel spans. The emerging span vocabulary is OTel GenAI: `invoke_agent`, `chat`, `execute_tool`.

### Cited Findings
- Python asyncio: "If no *context* is provided, the Task copies the current context and later runs its coroutine in the copied context". `create_task` accepts a keyword-only `context=`. `asyncio.gather` automatically schedules coroutines as Tasks. `asyncio.to_thread`: "the current `contextvars.Context` is propagated". `Task.get_context()` was added in 3.12. — [Python asyncio-task docs](https://docs.python.org/3/library/asyncio-task.html)
- Node `AsyncLocalStorage` (Stability 2 - Stable since v16.4.0) is used "to associate state and propagate it throughout callbacks and promise chains", similar to thread-local storage. `run(store, cb)` makes the store visible to async operations created inside the callback. `getStore()` returns `undefined` outside a context. Avoid `enterWith()` (Experimental), because the transition lasts "for the _entire_ synchronous execution" and leaks to sibling listeners. `AsyncLocalStorage.bind(fn)` and `AsyncLocalStorage.snapshot()` became stable in v23.11.0/v22.15.0. Callback-based code may lose context; promisify it or use `AsyncResource`. `withScope()` (Experimental, v25.9.0) is a disposable scope for `using`, with a caller-context leakage caveat in async functions. — [Node async_context](https://nodejs.org/api/async_context.html)
- OpenAI Agents SDK (Python) traces these by default: the whole `Runner.run`/`run_sync`/`run_streamed` in `trace()`, plus `task_span()`, `turn_span()`, `agent_span()`, `generation_span()` (LLM calls), `function_span()` (function tools), `guardrail_span()`, `handoff_span()`, `transcription_span()`/`speech_span()`/`speech_group_span()`, and `custom_span()`. The default trace name is `"Agent workflow"`. Task/turn spans can be disabled with `RunConfig(tracing={"include_task_and_turn_spans": False})`. — [OpenAI Agents SDK tracing](https://openai.github.io/openai-agents-python/tracing/)
- Agents SDK context: "The current trace is tracked via a Python contextvar", and spans "are nested under the nearest current span". Multiple runs can be grouped with `with trace("Joke workflow"): ...`. Manual `trace.start(mark_as_current=...)`/`finish(reset_current=...)` is also available. — [OpenAI Agents SDK tracing](https://openai.github.io/openai-agents-python/tracing/)
- Agents SDK export pipeline: `TraceProvider` → `BatchTraceProcessor` (exports "every few seconds" plus a final flush at exit) → `BackendSpanExporter` → OpenAI. `add_trace_processor()` adds a processor (the OpenAI export continues). `set_trace_processors()` replaces the defaults. Long-running workers should call `flush_traces()`. Processor exceptions are caught so other processors keep receiving callbacks. More than 30 third-party processors are listed (Langfuse, LangSmith, Arize Phoenix, Braintrust, Datadog, MLflow, W&B, Logfire, etc.). — [OpenAI Agents SDK tracing](https://openai.github.io/openai-agents-python/tracing/)
- `TracingProcessor` abstract methods: `on_trace_start(trace)`, `on_trace_end(trace)`, `on_span_start(span)`, `on_span_end(span)`, `shutdown()`, `force_flush()`, plus the optional non-abstract `on_function_tool_call_id(span, call_id)`. `TracingExporter.export(items: list[Trace | Span])`. — [openai-agents-python processor_interface.py](https://github.com/openai/openai-agents-python/blob/main/src/agents/tracing/processor_interface.py)
- **Vercel AI SDK change:** current docs use `@ai-sdk/otel` with `registerTelemetry(new OpenTelemetry())` once at startup, after which "supported AI SDK calls emit telemetry events by default". Per-call options live under `telemetry` (`functionId`, `isEnabled`, `recordInputs`, `recordOutputs`, `integrations`, `includeRuntimeContext`, `includeToolsContext`), not the older `experimental_telemetry`. Next.js: `registerOTel({ serviceName })` from `@vercel/otel` in `instrumentation.ts`, then `registerTelemetry(...)`. — [AI SDK telemetry](https://ai-sdk.dev/docs/ai-sdk-core/telemetry)
- AI SDK span names: GenAI integration `invoke_agent {modelId}` (root), `step {n}`, `chat {modelId}`, `execute_tool {toolName}`, `embeddings {modelId}`, `rerank {modelId}`. Legacy (`LegacyOpenTelemetry`): `ai.generateText`, `ai.generateText.doGenerate`, `ai.streamText`, `ai.streamText.doStream`, `ai.toolCall`, `ai.embed*`. Tool attributes: `gen_ai.tool.call.arguments`, `gen_ai.tool.call.result`, `gen_ai.execute_tool.duration`. — [AI SDK telemetry](https://ai-sdk.dev/docs/ai-sdk-core/telemetry)
- AI SDK custom `Telemetry` interface (all methods optional): `onStart`, `onStepStart`, `onLanguageModelCallStart`, `onLanguageModelCallEnd`, `onToolExecutionStart`, `onToolExecutionEnd`, `onStepEnd`, `onStepError`, `onEmbedEnd`, `onRerankEnd`, `onEnd`, `onAbort`, `onError`. Integration errors are caught. In Node, a tracing channel is exposed as `AI_SDK_TELEMETRY_TRACING_CHANNEL` (`ai:telemetry`). `OpenTelemetry({ enrichSpan })` adds custom attributes. — [AI SDK telemetry](https://ai-sdk.dev/docs/ai-sdk-core/telemetry)
- OTel GenAI semconv moved out of the main semconv repo into `open-telemetry/semantic-conventions-genai` (the old opentelemetry.io page now says "GenAI semantic conventions have moved..."). The new repo covers "spans, metrics, and events for GenAI clients, MCP ... and provider-specific conventions". Status is still "Development". — [opentelemetry.io gen-ai-spans (moved notice)](https://opentelemetry.io/docs/specs/semconv/gen-ai/gen-ai-spans/); [semantic-conventions-genai repo](https://github.com/open-telemetry/semantic-conventions-genai); [client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md)
- OTel inference span `gen_ai.client.inference`: name `{gen_ai.operation.name} {gen_ai.request.model}`, kind `CLIENT`. Required: `gen_ai.operation.name` (`chat`, `generate_content`, `text_completion`, `realtime_inference`), `gen_ai.provider.name` (`openai`, `anthropic`, `gcp.gen_ai`). Conditionally required: `error.type`, `gen_ai.conversation.id`, `gen_ai.request.model`, `gen_ai.request.stream`, `gen_ai.request.service_tier`, `gen_ai.response.service_tier`, `gen_ai.prompt.name`/`version`. Recommended: `gen_ai.response.model`, `gen_ai.response.id`, `gen_ai.response.finish_reasons`, usage attributes, request params, `gen_ai.request.reasoning.level`, `gen_ai.conversation.compacted`. — [client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md)
- The GenAI repo also defines `fetch_response` spans (retrieving a stored/background response by `gen_ai.response.id`, with `gen_ai.request.stream_cursor` for resuming streams) and memory operation spans (`create_memory_store`, `search_memory`, `create_memory`, `update_memory`, `upsert_memory`, `delete_memory`, `delete_memory_store`). — [gen-ai-spans.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/gen-ai-spans.md)

### Inferences
- **Core context primitive:**
  ```python
  _current: ContextVar["Span | None"] = ContextVar("llmtrace_current_span", default=None)
  @contextmanager
  def span(name, kind):
      parent = _current.get(); s = Span(name, kind, parent=parent, trace_id=parent.trace_id if parent else new_id())
      tok = _current.set(s)
      try: yield s
      except BaseException as e: s.set_error(e); raise
      finally: _current.reset(tok); s.end()
  ```
  ```ts
  const als = new AsyncLocalStorage<Span>();
  export function withSpan<T>(name: string, fn: (s: Span) => Promise<T>) {
    const parent = als.getStore(); const s = new Span(name, parent);
    return als.run(s, () => fn(s)).then(r => (s.end(), r), e => { s.error(e); s.end(); throw e; });
  }
  ```
  With this, `asyncio.gather(tool_a(), tool_b())` and `Promise.all([toolA(), toolB()])` yield sibling spans under the same parent, because each Task or promise chain captured the parent context at creation.
- **Thread pools:** `loop.run_in_executor` / `ThreadPoolExecutor.submit` do not carry contextvars the way `asyncio.to_thread` does. Wrap submitted callables with `contextvars.copy_context().run`. This is standard Python behaviour but was not verified in the fetched pages.
- **Agent-loop model:** trace (session/conversation) → `invoke_agent` span → `step n`/turn span → `chat` (generation) span + `execute_tool` spans. Record each tool call's `id`, name, arguments (from the LLM response's `tool_calls` / `tool_use` blocks), and link the later `execute_tool` span to that call id. The OpenAI Agents SDK `on_function_tool_call_id` hook exists for exactly this. Adopting OTel GenAI names (`invoke_agent`, `chat`, `execute_tool`) makes spans interoperable with Vercel AI SDK output and OTel backends.
- **Framework strategy:** prefer framework-native hooks over patching framework internals. Use a `TracingProcessor` for the OpenAI Agents SDK, a `Telemetry` integration or OTel span ingestion for the Vercel AI SDK, and a callback handler for LangChain/LangGraph. When a framework already emits a generation span and your provider patch is also active, suppress one of them (section 1).

### Gaps
- LangChain/LangGraph callback handler API (`BaseCallbackHandler.on_llm_start/on_llm_end/on_tool_start/on_chain_start` with `run_id`/`parent_run_id`) was not re-verified this session.
- Anthropic SDK / Claude Agent SDK tracing hooks (e.g., OTel export or hooks for tool calls) were not fetched, so no verified details.
- The OTel `invoke_agent`/`execute_tool` span attribute tables (in `execute-tool.md` and the agent-spans doc) were not fetched. Only their names were confirmed, via the AI SDK docs and repo references.
- Node docs do not explicitly describe `Promise.all` behaviour or the AsyncContextFrame default in recent Node versions. Not verified.

---

## 4. Token usage fields returned by major providers (exact names, Dec 2026)

### Takeaway
The three providers count tokens differently, so a single normalizer is mandatory. OpenAI `prompt_tokens`/`input_tokens` **include** cached tokens (`cached_tokens` is a sub-count). Anthropic `input_tokens` **excludes** cache reads and writes, which are separate top-level counts. Gemini `promptTokenCount` **includes** `cachedContentTokenCount`, and thoughts are reported separately in `thoughtsTokenCount` (counted in `totalTokenCount`). New in 2026: OpenAI reports cache writes (`cache_write_tokens`, with 30m/12h TTL breakdown in Responses). Anthropic usage carries `service_tier`, `inference_geo` and per-`iterations` breakdowns. Gemini reports `serviceTier` inside `usageMetadata`.

### Cited Findings

**OpenAI – Chat Completions (`CompletionUsage`)**
- `prompt_tokens`, `completion_tokens`, `total_tokens`, `prompt_tokens_details`, `completion_tokens_details`. — [openai-python completion_usage.py](https://github.com/openai/openai-python/blob/main/src/openai/types/completion_usage.py)
- `prompt_tokens_details`: `cached_tokens`, `cache_write_tokens` ("Prompt tokens written to cache, unadjusted"), `audio_tokens`, `image_tokens`, `text_tokens`. — [completion_usage.py](https://github.com/openai/openai-python/blob/main/src/openai/types/completion_usage.py)
- `completion_tokens_details`: `reasoning_tokens`, `audio_tokens`, `text_tokens`, `accepted_prediction_tokens`, `rejected_prediction_tokens` (rejected predicted tokens "still count toward billing, output, and context window limits"). — [completion_usage.py](https://github.com/openai/openai-python/blob/main/src/openai/types/completion_usage.py)

**OpenAI – Responses API (`ResponseUsage`)**
- `input_tokens`, `input_tokens_details` (`cached_tokens`, `cache_write_tokens`, optional `cache_write_tokens_details` with `ttl_30m_tokens` and `ttl_12h_tokens`), `output_tokens`, `output_tokens_details` (`reasoning_tokens`), `total_tokens`. — [openai-python response_usage.py](https://github.com/openai/openai-python/blob/main/src/openai/types/responses/response_usage.py)
- The pricing page now has separate "30m cache write" and "12h cache write" price columns for some models, which matches the TTL breakdown above. — [OpenAI pricing](https://developers.openai.com/api/docs/pricing)

**Anthropic – Messages API `usage`**
- `input_tokens` = "Number of input tokens that were not read from or used to create a cache (that is, tokens after the last cache breakpoint)". `cache_creation_input_tokens` = tokens written to cache. `cache_read_input_tokens` = tokens read from cache. Formula: `total_input_tokens = cache_read_input_tokens + cache_creation_input_tokens + input_tokens`. — [Claude prompt caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching)
- Nested `cache_creation: { ephemeral_5m_input_tokens, ephemeral_1h_input_tokens }`. "The `cache_creation_input_tokens` field equals the sum of the values in the `cache_creation` object." The example response also includes `"service_tier": "standard"`, `"inference_geo": "global"` and an `iterations` array of per-iteration usage objects (`type: "message"`). — [Claude prompt caching](https://platform.claude.com/docs/en/build-with-claude/prompt-caching)
- `server_tool_use: { web_search_requests | web_fetch_requests | code_execution_requests }` counts are reported in `usage`. — [Claude pricing](https://platform.claude.com/docs/en/about-claude/pricing)
- In streaming, usage first appears on `message_start.message.usage`, and `message_delta.usage` is cumulative (section 2). — [Claude streaming](https://platform.claude.com/docs/en/build-with-claude/streaming)

**Google Gemini – `usageMetadata` (GenerateContentResponse)**
- `promptTokenCount` ("When `cached_content` is set, this includes the cached tokens"), `cachedContentTokenCount`, `candidatesTokenCount`, `toolUsePromptTokenCount`, `thoughtsTokenCount`, `totalTokenCount` (prompt + tool-use prompt + thoughts + candidates), `promptTokensDetails`, `cacheTokensDetails`, `candidatesTokensDetails`, `toolUsePromptTokensDetails` (each `ModalityTokenCount[]` = `{modality: TEXT|IMAGE|VIDEO|AUDIO|DOCUMENT, tokenCount}`), and `serviceTier` (`unspecified|standard|flex|priority`), nested under `usageMetadata`. The response also has `modelVersion` and `responseId`. — [Gemini API reference, generate-content](https://aistudio.google.com/api-reference/generate-content) (ai.google.dev/api/generate-content now 301-redirects here)
- Gemini pricing labels output as "Output price (including thinking tokens)". — [Gemini pricing](https://aistudio.google.com/docs/pricing)

**Normalized/semantic-convention targets**
- OTel GenAI: `gen_ai.usage.input_tokens` "SHOULD include cached tokens and input tokens of all modalities". `gen_ai.usage.cache_read.input_tokens`, `gen_ai.usage.cache_write.input_tokens`, and `gen_ai.usage.reasoning.output_tokens` (which SHOULD be included in `gen_ai.usage.output_tokens`), plus `gen_ai.usage.audio.*`, `gen_ai.usage.image.*`, `gen_ai.usage.text.*`. The cache-write attribute is `cache_write`, not `cache_creation`. — [OTel client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md)
- Vercel AI SDK GenAI integration emits `gen_ai.usage.input_tokens`, `gen_ai.usage.output_tokens`, `gen_ai.usage.cache_read.input_tokens`. Legacy emits `ai.usage.promptTokens`/`ai.usage.completionTokens`. — [AI SDK telemetry](https://ai-sdk.dev/docs/ai-sdk-core/telemetry)
- Langfuse's opposite convention: each `usage_details` key is a "separate, non-overlapping bucket". `input` excludes `input_*` keys. Inclusive provider counts must be converted (e.g., prompt 17903 with 17817 cached → `input: 86`, `input_cached_tokens: 17817`). Langfuse maps the OpenAI schema (`prompt_tokens`→`input`, `prompt_tokens_details.*`→`input_*`, etc.) and subtracts detail counts. Recognition is strict: an extra key such as a gateway `cost` field makes it store flat keys with no subtraction. OTel `gen_ai.usage.*` values have cache reads/writes subtracted from `input`. — [Langfuse token & cost tracking](https://langfuse.com/docs/observability/features/token-and-cost-tracking)
- OpenRouter normalizes to OpenAI shapes and adds `cost`, `cost_details.upstream_inference_cost` (split into `upstream_inference_input_cost`/`_output_cost` on Responses, `upstream_inference_prompt_cost`/`_completions_cost` on Chat), and `is_byok`. Responses `input_tokens_details` includes `cache_write_tokens`. — [OpenRouter usage accounting](https://openrouter.ai/docs/use-cases/usage-accounting)

### Inferences
- **Normalization table** (store raw provider usage verbatim **and** a normalized, exclusive-bucket record):

  | Normalized bucket | OpenAI Chat | OpenAI Responses | Anthropic | Gemini |
  |---|---|---|---|---|
  | input_uncached | `prompt_tokens - cached_tokens - (cache_write_tokens?)` | `input_tokens - cached_tokens - (cache_write_tokens?)` | `input_tokens` | `promptTokenCount - cachedContentTokenCount` (+`toolUsePromptTokenCount`?) |
  | input_cache_read | `prompt_tokens_details.cached_tokens` | `input_tokens_details.cached_tokens` | `cache_read_input_tokens` | `cachedContentTokenCount` |
  | input_cache_write (by TTL) | `prompt_tokens_details.cache_write_tokens` | `cache_write_tokens` / `ttl_30m_tokens`, `ttl_12h_tokens` | `cache_creation.ephemeral_5m_input_tokens`, `ephemeral_1h_input_tokens` | n/a (explicit caches billed as storage/hour) |
  | output_visible | `completion_tokens - reasoning_tokens` | `output_tokens - reasoning_tokens` | `output_tokens` (thinking not split out) | `candidatesTokenCount` |
  | output_reasoning | `completion_tokens_details.reasoning_tokens` | `output_tokens_details.reasoning_tokens` | (not separately reported) | `thoughtsTokenCount` |
  | server tools | n/a (tool calls billed per call) | (per-call tool pricing) | `server_tool_use.*_requests` | grounding requests |
  | tier signals | `service_tier` | `service_tier` | `service_tier`, `inference_geo` | `usageMetadata.serviceTier` |

  The OTel-inclusive view (`gen_ai.usage.input_tokens = uncached + cache_read + cache_write`; `output_tokens = visible + reasoning`) is a computed projection of the same buckets. Emit both representations: OTel attributes for interoperability and exclusive buckets for cost math.
- **Gemini thinking:** because `totalTokenCount` lists thoughts separately from candidates and output pricing "includes thinking tokens", the safe billing formula is `output_billable = candidatesTokenCount + thoughtsTokenCount`. This is inferred, not stated, on the reference page.
- **Anthropic reasoning:** Anthropic does not split thinking tokens out of `output_tokens` in the usage fields seen. Treat `output_tokens` as fully billable output.
- **`iterations` (Anthropic):** when present, a single API response can contain several internal iterations (e.g., server-tool loops or fallbacks). Use the top-level totals for billing and the per-iteration entries for drill-down. Do not sum both.

### Gaps
- Whether OpenAI's `cache_write_tokens` is a subset of `prompt_tokens`/`input_tokens` (like `cached_tokens`) is not stated explicitly ("unadjusted" is ambiguous). Verify against billing before subtracting.
- Whether Gemini `toolUsePromptTokenCount` is billed at the input rate and whether it is included in `promptTokenCount` were not confirmed.
- Exact Anthropic usage-object reference (full `Usage` schema on the Messages API page) was not fetched. Fields above come from the caching, pricing and streaming docs.
- Gemini Live / audio and OpenAI Realtime usage shapes were not covered.

---

## 5. Cost calculation: price tables, sources, aliases, tiered/batch/service-tier pricing, update strategy, capture-time vs query-time

### Takeaway
Cost = Σ(bucket tokens × bucket price) + per-request fees (server-tool calls). The price is selected by model × date × context-length tier × service tier (batch/flex/standard/priority-fast) × region/geo × cache TTL. 2026 pricing makes simple "input/output + 0.1× cached" tables wrong. Cache-hit multipliers differ per model (0.025×, 0.05×, 0.1× on Anthropic). There are long-context tiers (OpenAI >272K; Gemini 3.1 Pro >200K; Claude Haiku 5.5 >100K, while Claude 4.6+ models have no long-context premium). Cache writes are priced per TTL (Anthropic 5m/1h; OpenAI 30m/12h). Fast/priority modes cost 2–6×, and region/geo uplifts are 10%. Recommended design: store provider-native usage plus normalized buckets and pricing-relevant request attributes. Compute cost at ingestion against a versioned price table (or accept provider/gateway-reported cost when present) and keep the ability to recompute. Langfuse computes at ingestion and does not retroactively update.

### Cited Findings

**Price sources**
- LiteLLM's `model_prices_and_context_window.json` is very large: about 5.4M characters when fetched in Dec 2026. Its `sample_spec` documents `input_cost_per_token`, `output_cost_per_token`, `output_cost_per_reasoning_token`, `input_cost_per_audio_token`, `cache_read_input_token_cost`, `cache_creation_input_token_cost`, `cache_creation_input_token_cost_above_1hr`, `input_cost_per_token_batches`/`output_cost_per_token_batches`, `*_priority`/`*_flex` variants, `search_context_cost_per_query` (low/medium/high), `file_search_cost_per_1k_calls`, `code_interpreter_cost_per_session`, `output_cost_per_video_clip`, `litellm_provider`, `mode`, `max_input_tokens`/`max_output_tokens`, `deprecation_date`, and supported regions. — [LiteLLM model_prices_and_context_window.json](https://github.com/BerriAI/litellm/blob/main/model_prices_and_context_window.json)
- Example LiteLLM entry `anthropic.claude-opus-4-5-20251101-v1:0` (provider `bedrock_converse`): input 5e-06/token, output 2.5e-05, cache read 5e-07, cache write 6.25e-06, 1h cache write 1e-05, max 200,000 input / 64,000 output, deprecation date 2027-05-23 with successor `anthropic.claude-opus-5-5`. Prices are per token (not per 1M) and keys are provider-prefixed model IDs. — [LiteLLM JSON](https://github.com/BerriAI/litellm/blob/main/model_prices_and_context_window.json)
- LiteLLM helpers: `response._hidden_params["response_cost"]` ("LiteLLM returns `response_cost` in all calls"), `cost_per_token` (uses "the live list from `api.litellm.ai`"), `completion_cost` (combines `token_counter` and `cost_per_token`), `model_cost` dict, and `litellm.register_model({...})` (dict or URL to JSON) to add/override pricing. `LITELLM_LOCAL_MODEL_COST_MAP="True"` uses the bundled copy (warning: "you will need to upgrade to get updated pricing, and newer models"). — [LiteLLM token usage docs](https://docs.litellm.ai/docs/completion/token_usage)
- Langfuse model definitions: inferred cost matches the generation's `model` against a definition's match pattern (a **Postgres regex**). Prices are stored per usage-type key and must match `usage_details` keys exactly. Precedence is Project > Organization > Langfuse default. Among same-level matches, the latest start date wins (start date is **not** compared to the generation timestamp). There is no fallback across definitions, so usage types missing from the winning tier stay unpriced. Definitions are managed via UI or `/api/public/models`. — [Langfuse token & cost tracking](https://langfuse.com/docs/observability/features/token-and-cost-tracking)
- Langfuse pricing tiers: each tier has Name, Priority (0 = default), Conditions, and Prices, and the first matching tier wins. Conditions can test usage details (regex over keys, summed, compared with `gt/gte/lt/lte/eq/neq`), model parameters, or metadata. Examples: Claude Sonnet 4.5 "Large Context" tier `input > 200000`, and OpenAI Fast-mode tiers matching model parameter `service_tier` ∈ {`fast`, `priority`}. — [Langfuse token & cost tracking](https://langfuse.com/docs/observability/features/token-and-cost-tracking)
- Langfuse timing: ingested cost takes priority over inferred cost. Cost is calculated at ingestion. Updated default prices apply only to generations ingested afterwards ("Stored generations keep their original cost"), and no recalculation of existing data is described. Langfuse "no longer estimates token counts from inputs and outputs". It captures OpenRouter cost directly and LiteLLM cost from each response. — [Langfuse token & cost tracking](https://langfuse.com/docs/observability/features/token-and-cost-tracking)
- OpenRouter returns authoritative `usage.cost` in every response (no opt-in needed anymore). Usage can also be looked up later via the generation endpoint using the response `id`. — [OpenRouter usage accounting](https://openrouter.ai/docs/use-cases/usage-accounting)

**Anthropic pricing rules (first-party, Dec 2026)**
- Multipliers relative to base input: 5-minute cache write 1.25×, 1-hour cache write 2×, cache read 0.1× "on most models". Cache hits are 0.025× on Claude Fable/Mythos 5.1–5.2 and 0.05× on Claude Opus 5.5 and Sonnet 5.5. "These multipliers stack with other pricing modifiers, including the Batch API discount and data residency." — [Claude pricing](https://platform.claude.com/docs/en/about-claude/pricing)
- Example rows: Claude Opus 5.5 $4 input / $5 5m-write / $8 1h-write / $0.20 cache hit / $20 output per MTok. Claude Sonnet 4.6 $3 / $3.75 / $6 / $0.30 / $15. Claude Haiku 4.5 $1 / $1.25 / $2 / $0.10 / $5. — [Claude pricing](https://platform.claude.com/docs/en/about-claude/pricing)
- Batch API: 50% off input and output. — [Claude pricing](https://platform.claude.com/docs/en/about-claude/pricing)
- Long context: "Claude 4.6 and later models (except Claude Haiku 5.5) ... include the full 1M token context window at standard pricing". Claude Haiku 5.5 charges higher prices when the prompt is over 100,000 tokens ($0.10 → $0.50 input). "A request's prompt length counts all of its input tokens, including cache reads and cache writes", and each request is priced on its own. — [Claude pricing](https://platform.claude.com/docs/en/about-claude/pricing). Langfuse still ships a >200K "Large Context" tier for Claude Sonnet 4.5, which shows that tier rules differ by model generation. — [Langfuse](https://langfuse.com/docs/observability/features/token-and-cost-tracking)
- Data residency: `inference_geo: "us"` applies 1.1× to all token categories for Claude 4.6+. Bedrock/Vertex regional endpoints carry a 10% premium over global. Fast mode has premium rates (e.g., Opus 5.5 $8/$40), stacks with caching and geo multipliers, and is unavailable with Batch. — [Claude pricing](https://platform.claude.com/docs/en/about-claude/pricing)
- Per-request fees: web search $10 per 1,000 searches (errors not billed). Web fetch has no extra fee. Code execution is free with `web_search_20260209`/`web_fetch_20260209`; otherwise it is billed per container-hour ($0.05/hr after 1,550 free hours/month, 5-minute minimum). Managed Agents session runtime is $0.08 per session-hour. — [Claude pricing](https://platform.claude.com/docs/en/about-claude/pricing)
- Tokenizer drift: "Claude 4.7 and later models ... use a newer tokenizer" that "produces approximately 30% more tokens for the same text". — [Claude pricing](https://platform.claude.com/docs/en/about-claude/pricing)

**OpenAI pricing rules (Dec 2026)**
- Columns: input, cached input, output, "30m cache write", "12h cache write", repeated for long context. "Short context: ≤272K input tokens. Long context: >272K input tokens." Example: gpt-6.2-sol $2.00 input / $0.10 cached / $10.00 output / $2.50 30m-write / $5.00 12h-write, and long-context $4.00 / $0.20 / $15.00. gpt-5.5 shows no cache-write prices. — [OpenAI pricing](https://developers.openai.com/api/docs/pricing)
- Processing tiers: Batch = ½ Standard. Flex = ½ Standard ("as we wind down the beta"). "Priority processing was renamed Fast mode on July 30, 2026" (~2× Standard; gpt-5.5 2.5×). Ultrafast is 3× through Feb 28, 2027 and 6× from Mar 1, 2027. Background requests are 30% (2-hour window) or 40% (8-hour window) below Standard. Regional processing +10% for models released on/after Mar 5, 2026. Private Inference +40%. Web search $10/1k calls plus search content tokens at model rates. File search $2.50/1k calls. Containers $0.03–$1.92 per 20-minute session. — [OpenAI pricing](https://developers.openai.com/api/docs/pricing)

**Gemini pricing rules (Dec 2026)**
- Gemini 3.1 Pro Preview: input $2.00 (prompts ≤200k) / $4.00 (>200k). Output (incl. thinking) $12.00 / $18.00. Context caching $0.20 / $0.40. Cache storage $4.50 per 1M tokens per hour. Gemini 3.6 Flash has date-scheduled prices: $0.75 input / $3.75 output through Dec 31, 2026, then $1.50 / $7.50 from Jan 1, 2027. Batch = 50% of Standard. Flex matches Batch. Priority is higher (3.1 Pro $3.60/$21.60). Google Search grounding: 5,000 free requests/month shared across Gemini 3+, then $14 per 1,000. — [Gemini pricing](https://aistudio.google.com/docs/pricing) (ai.google.dev/gemini-api/docs/pricing now 301-redirects here)

### Inferences
- **What to capture per generation for cost** (beyond tokens): `provider`, `request.model` **and** `response.model` (resolved snapshot; OTel distinguishes `gen_ai.request.model`/`gen_ai.response.model`; Anthropic can fall back mid-stream to another model), `service_tier` (request and response), `inference_geo`/region/endpoint type, `batch` flag, cache TTL breakdown, server-tool request counts, `timestamp` (for date-effective pricing like Gemini 3.6 Flash's Jan 1, 2027 change), and gateway-reported cost if any.
- **Model-ID resolution:** normalize (lowercase, strip provider prefixes like `openai/`, `anthropic.`, `us.anthropic.`, Bedrock `-v1:0` suffixes and Azure deployment names via a user-supplied `base_model` mapping). Then match by ordered regex patterns (the Langfuse approach), where each pattern covers the alias and dated snapshots (e.g., `^claude-haiku-4-5(-\d{8})?$`). Prefer an exact snapshot match over an alias match. Unknown models get `cost=null` + `cost_status="unpriced"`. Never fall back to a "similar" model silently.
- **Price-table schema** (per model, versioned by `effective_from`): `{input, output, cache_read, cache_write: {5m, 1h, 30m, 12h}, reasoning?: (default = output), per_request: {web_search, grounding, ...}, tiers: [{condition: "total_input > 200000", overrides...}], service_tier_multipliers or explicit prices: {batch, flex, priority/fast, ultrafast}, geo_multiplier: {us: 1.1}}`. Prefer **explicit per-tier prices** over global multipliers, because multipliers vary by model (e.g., gpt-5.5 Fast is 2.5× not 2×; cache-hit multiplier varies 0.025–0.1×).
- **Anthropic cost sketch:**
  ```python
  def anthropic_cost(u, P, *, batch=False, geo="global"):
      prompt_len = u.input_tokens + u.cache_read_input_tokens + u.cache_creation_input_tokens  # tier uses ALL input
      p = P.tier_for(prompt_len)                       # e.g., Haiku 5.5 >100k
      cc = u.cache_creation or {}
      w5 = cc.get("ephemeral_5m_input_tokens", u.cache_creation_input_tokens if not cc else 0)
      w1 = cc.get("ephemeral_1h_input_tokens", 0)
      c = (u.input_tokens*p.input + w5*p.cache_write_5m + w1*p.cache_write_1h
           + u.cache_read_input_tokens*p.cache_read + u.output_tokens*p.output) / 1e6
      if batch: c *= 0.5
      if geo == "us": c *= 1.1
      c += (u.server_tool_use or {}).get("web_search_requests", 0) * P.web_search_per_req
      return c
  ```
  OpenAI: `uncached = prompt_tokens - cached_tokens` (minus `cache_write_tokens` only if verified as a subset). Pick the long-context column when `prompt_tokens > 272K`, and apply the `service_tier` price set. Reasoning tokens are already inside `completion_tokens`, so do not add them twice. Gemini: `output = candidates + thoughts`, `cached = cachedContentTokenCount`, `uncached = promptTokenCount - cachedContentTokenCount`, with the tier chosen by `promptTokenCount` (≤/>200k). Cache **storage** ($/1M tokens/hour) is not derivable from per-request usage and needs a separate cost line if tracked.
- **Capture-time vs query-time:** compute at **ingestion** (server-side, not in the client SDK) with a `price_table_version` stamped on each record. Store raw usage so cost can be **recomputed** when prices are corrected or the user adds custom/negotiated pricing. Langfuse's "no retroactive update" behaviour is a known limitation. Computing in the client SDK forces an SDK upgrade for every price change, which is the same problem LiteLLM warns about for its local cost map. If a gateway or provider returns authoritative cost (OpenRouter `usage.cost`, LiteLLM `response_cost`), store it as `cost_source="reported"` and give it priority over inferred cost (Langfuse's rule). Enterprise discounts (Anthropic volume/private offers, CCU conversions on marketplaces) mean list-price cost is an estimate. Allow per-project price overrides (project > org > default precedence, like Langfuse).
- **Keeping tables current:** sync from LiteLLM's JSON on a schedule (it is the broadest community source, with deprecation dates and successors). Overlay a curated diff for models whose rules the JSON can't express (per-model cache-hit multipliers, date-scheduled price changes, per-TTL writes). Alert on "unpriced model seen". Don't estimate tokens with local tokenizers: tokenizers change across model generations (~30% more tokens on Claude 4.7+), and Langfuse dropped token estimation.

### Gaps
- LiteLLM's tiered-pricing keys (e.g., `input_cost_per_token_above_200k_tokens`) and `cost_calculator.py` logic were not visible in the fetched portion of the 5.4M-char JSON. Their exact names and current coverage are unverified this session.
- Whether OpenAI bills reasoning tokens at the output rate is not stated on the pricing page fetched (widely understood to be the case; not verified here).
- Gemini 2.5 Pro text-model pricing and the Gemini 4 series "different billing callout" were in a truncated part of the page.
- No primary source found on OpenAI's `cache_write_tokens` billing semantics relative to `prompt_tokens`.

---

## 6. Data privacy at capture time: PII masking/redaction, payload truncation, opt-out of capturing inputs/outputs

### Takeaway
The industry default is shifting toward **not capturing content unless the user opts in**. OTel GenAI says instrumentations "SHOULD NOT capture [content] by default" and defines `OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT` (default `NO_CONTENT`) plus an external-storage hook. Vendor SDKs (OpenAI Agents SDK, Vercel AI SDK) still record inputs/outputs by default with flags to turn them off. Masking should run in-process before export, at two levels: an attribute-level `mask(data)` hook and an export-time span-batch hook that also covers third-party instrumentation. Collector-side redaction is a central backstop.

### Cited Findings
- OTel GenAI: instrumentations "SHOULD NOT capture them by default, but SHOULD provide an option for users to opt in". `OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT` accepts `NO_CONTENT` (default), `SPAN_ONLY`, `EVENT_ONLY`, `SPAN_AND_EVENT` (case-insensitive; invalid → `NO_CONTENT`). External content storage is set via `OTEL_INSTRUMENTATION_GENAI_CONTENT_HOOK` (upload format `json`/`jsonl`, default queue size 20). Content attributes are opt-in: `gen_ai.input.messages`, `gen_ai.output.messages`, `gen_ai.system_instructions`, `gen_ai.tool.definitions`, with matching `*_ref` attributes pointing to external storage. — [OTel gen-ai-spans.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/gen-ai-spans.md); [client-inference.md](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/gen-ai/client-inference.md)
- OpenAI Agents SDK: `RunConfig.trace_include_sensitive_data` (default `True`) controls whether generation/function spans store inputs/outputs. The env default is `OPENAI_AGENTS_TRACE_INCLUDE_SENSITIVE_DATA`. When `False`, Responses spans omit input/output but keep `response_id` on official endpoints. Audio spans include base64 PCM by default (`VoicePipelineConfig.trace_include_sensitive_audio_data`). Tracing can be fully disabled with `OPENAI_AGENTS_DISABLE_TRACING=1`, `set_tracing_disabled(True)`, or `RunConfig.tracing_disabled`. — [OpenAI Agents SDK tracing](https://openai.github.io/openai-agents-python/tracing/)
- Vercel AI SDK: "By default, both inputs and outputs are recorded". Per-call `recordInputs: false` / `recordOutputs: false`, and `telemetry: { isEnabled: false }` opts a call out. — [AI SDK telemetry](https://ai-sdk.dev/docs/ai-sdk-core/telemetry)
- Langfuse masking runs in the SDK "before trace data leaves your application". Python has two hooks. `mask_otel_spans(*, params: MaskOtelSpansParams) -> Optional[MaskOtelSpansResult]` (recommended) runs at export time on batches of OTel spans, **including third-party instrumentation**, and returns `OtelSpanPatch`es with `delete_attributes`/`set_attributes`. If the hook raises or returns an invalid result, **the whole batch is dropped**. The legacy `Langfuse(mask=fn)` with `fn(*, data, **kwargs)` runs synchronously on SDK-set attributes only. JS/TS: `new LangfuseSpanProcessor({ mask: ({ data }) => ... })` is applied to `input`, `output` and `metadata` of every observation (data is stringified JSON). Examples: regex redaction of credit cards (`\b(?:\d[ -]*?){13,19}\b`), emails and phones. OTel Collector attributes/redaction/transform processors can mask centrally (the filter processor drops whole spans). — [Langfuse masking](https://langfuse.com/docs/observability/features/masking)
- OpenInference's instrumentors accept a `TraceConfig` object at instrument time (used for hiding inputs/outputs per its design). Exact application was not visible in the fetched file. — [openinference openai __init__.py](https://github.com/Arize-ai/openinference/blob/main/python/instrumentation/openinference-instrumentation-openai/src/openinference/instrumentation/openai/__init__.py)
- openai-node debug logging redacts auth headers and summarizes large request/response bodies, a precedent for truncation in logs. — [openai-node README](https://github.com/openai/openai-node)

### Inferences
- **SDK privacy config surface:** `capture_content: "none" | "metadata_only" | "full"` (respect `OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT` when set), per-call overrides (`record_inputs`/`record_outputs`, as in the AI SDK), a synchronous `mask(value, path, span)` hook applied when attributes are set, and an export-time batch hook for spans from other instrumentations. Make the mask hook **fail-closed per field** (replace that field with `"[MASK_ERROR]"`) instead of dropping the whole batch, which is Langfuse's behaviour and loses data.
- **Always capture non-content telemetry** even when content capture is off: model, token usage, cost, latency, TTFT, finish reason, error type, request IDs (`_request_id`/`x-request-id`), and tool names. These are required for cost and performance analytics and carry low PII risk.
- **Truncation/size limits:** cap each attribute (e.g., 32–256 KB) and total span payload size. Replace base64 images/audio/PDF blocks with `{type, mime, bytes, sha256}` placeholders, or upload them to blob storage and reference them via `*_ref` (OTel's external-storage pattern). Record `truncated=true` and the original length. Audio spans with base64 PCM are a real size risk.
- **Never capture secrets:** strip `Authorization`/`x-api-key`/`api-key` headers and `api_key` kwargs at capture. HTTP-level interception is the riskiest technique here because it sees raw headers.
- **Order of operations:** mask → truncate → serialize → enqueue for async export. Masking after truncation can miss a PII token split at the cut boundary.

### Gaps
- No primary source fetched on Presidio/LLM Guard integration patterns or on Langfuse `@observe(capture_input=False, capture_output=False)`. The Langfuse masking page does not cover these.
- No authoritative source found for recommended default attribute-size limits in GenAI tracing (OTel general attribute-length limits exist via `OTEL_ATTRIBUTE_VALUE_LENGTH_LIMIT`, but they were not verified this session).
- How OpenInference's `TraceConfig` maps to env vars (e.g., hide inputs/outputs/images) was not verified.
