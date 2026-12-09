# Demo chatbot: an OpenRouter agent, traced into MongoDB

A small chat app that shows the SDK end to end, with no Docker. You chat with a tool-using agent
running on OpenRouter. Every turn is traced into MongoDB, and the app's **Traces** and **Costs**
pages read those traces back.

![Traces page](../../docs/images/chatbot-traces.png)

## Run it

You need Python 3.10+, a MongoDB connection string (Atlas works) and an OpenRouter API key.

```bash
# from the repo root
cp .env.example .env        # fill in MONGO_CONNECTION_STRING and OPENROUTER_API_KEY

cd examples/chatbot
python -m venv .venv
.venv/Scripts/python -m pip install -r requirements.txt          # macOS/Linux: .venv/bin/python
.venv/Scripts/python -m streamlit run app.py                     # web app at http://localhost:8501
.venv/Scripts/python cli.py                                      # or chat in the terminal
```

On first start, the app creates the `llm_spans` collection and its indexes in `MONGO_DATABASE`
(default `agent_observability`).

## What you'll see

- **Chat:** ask anything. These questions use the tools:
  - "what is 18% of 2,450?" uses the calculator.
  - "what time is it in Tokyo?" uses the clock.
  - "does tracing slow my app down?" uses the docs search.

  Under each answer is a footer with its LLM calls, tools, tokens, cost and time, and a
  **Trace →** button.
- **Traces:** each turn as a row; click one to see its spans on a timeline. Expand a span to see
  its prompt, output, token counts, cost and the provider that served it.
- **Costs:** spend, turns, LLM and tool calls, tokens, errors, and latency percentiles. Spend is
  shown over time, by model and by user.

## How it's built

| File | Role |
|---|---|
| [`agent.py`](agent.py) | The agent loop: call the model, run any tool calls, repeat until it answers (up to 6 steps). One turn is one trace. |
| [`tools.py`](tools.py) | `calculator` (safe arithmetic, never runs code), `current_time`, `search_docs`. Each call is a `tool` span. |
| [`runtime.py`](runtime.py) | Wiring: `MongoStore` → `llmtrace.init(capture_content=True)` → `llmtrace.wrap(OpenAI(base_url=OpenRouter))` |
| [`traces.py`](traces.py) | MongoDB queries behind the Traces and Costs pages |
| [`app.py`](app.py) / [`cli.py`](cli.py) | Streamlit web app / terminal chat |
| [`settings.py`](settings.py) | Reads the repo-root `.env` |

Two OpenRouter details the code handles:

- **Cost.** The agent asks OpenRouter to report each call's cost (`usage: {include: true}`), and
  the SDK stores that cost (`cost_source = "reported"`). With **BYOK** (your own provider key),
  OpenRouter's `cost` is only its own fee; the provider bills you separately. The SDK adds
  `cost_details.upstream_inference_cost`, so the stored cost is the real one.
- **Gemini tool calls.** The assistant message, with its `reasoning_details`, is sent back
  together with the tool results. Gemini needs this to continue a tool-calling turn.

## Tests

```bash
.venv/Scripts/python -m pytest      # no network: a fake OpenRouter and an in-memory MongoDB
```

## Notes

- `capture_content=True` is on because this is a demo and the viewer shows prompts and answers.
  Think twice before doing the same with real users' data; see the SDK's `mask` option.
- `requirements.txt` pins `pandas<3`. On one Windows machine with Application Control enabled,
  a compiled file of pandas 3.x was blocked, while 2.x loaded fine.
