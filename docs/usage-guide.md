# Usage guide

From a fresh clone to a traced agent you can watch live. Commands are for Windows PowerShell; on
macOS/Linux use `cp`, `export` and `source venv/bin/activate` instead.

## 1. Set up

You need Python 3.10+. The demo chatbot also needs a MongoDB connection string (Atlas works) and an
[OpenRouter](https://openrouter.ai) API key.

```powershell
git clone https://github.com/Mesa-School/agent_observability_sdk.git
cd agent_observability_sdk
Copy-Item .env.example .env          # fill in MONGO_CONNECTION_STRING and OPENROUTER_API_KEY
```

In connection strings, encode these characters in a password: `@` → `%40`, `#` → `%23`, `:` → `%3A`,
`/` → `%2F`, `%` → `%25`. For example, `My@pass#1` becomes `postgresql://postgres:My%40pass%231@localhost:5432/postgres`.

The SDK and the chatbot each have their own environment:

```powershell
cd sdk\python
python -m venv venv
.\venv\Scripts\Activate.ps1
python -m pip install -e ".[dev,postgres,mysql,mongo]"

deactivate
cd ..\..\examples\chatbot
python -m venv .venv
.\.venv\Scripts\Activate.ps1
python -m pip install -r requirements.txt
```

To use the SDK in your own app, see the [SDK README](../sdk/python/README.md).

## 2. Test the SDK

From `sdk\python`, with `venv` active:

```powershell
python -m pytest -q                       # database tests are skipped unless configured (section 5)
python examples\offline_demo.py           # fake agent, no keys: writes 20 spans to llmtrace-demo.jsonl
python benchmarks\overhead_benchmark.py   # time tracing adds per step
```

## 3. Run the chatbot

From `examples\chatbot`, with `.venv` active:

```powershell
python -m streamlit run app.py            # http://localhost:8501: Chat, Traces and Costs pages
python cli.py "What is 17% of 2340?"      # or chat in the terminal
python -m pytest -q                       # tests: no network, no API key
```

## 4. Watch traces arrive live

Run `python watch.py` in a second terminal (`Ctrl+Shift+5` in VS Code), then chat in the first:

```
15:45:48.265    llm   chat google/gemini-3.7-flash   2,017 ms  212 in / 51 out  $0.000700  trace 16923637
15:45:48.266    tool  current_time                       1 ms  trace 16923637
15:45:50.207    llm   chat google/gemini-3.7-flash   1,941 ms  291 in / 64 out  $0.000916  trace 16923637
15:45:50.207  agent chat_turn                        3,959 ms  user demo-user  trace 16923637
```

Each line shows when the step finished, its type and name, how long it took, the tokens in and out,
the cost, and the turn's ID. Indented lines are steps inside a turn; the whole turn (`chat_turn`)
comes last.

Tracing adds about 5–25 µs per step. Steps reach MongoDB about 0.2–0.5 s later, in the background,
and replies never wait for that. In Atlas, the traces are in database `agent_observability`,
collection `llm_spans`.

## 5. Use PostgreSQL

To browse your data, use pgAdmin 4 (installed with PostgreSQL) or the **PostgreSQL** extension for
VS Code. Create a database named `agent_observability` (in pgAdmin: right-click **Databases** →
**Create** → **Database**), then from `sdk\python` with `venv` active:

```powershell
$env:LLMTRACE_DSN = "postgresql://postgres:<password>@localhost:5432/agent_observability"
python -m llmtrace migrate postgres       # creates the llm_spans table
python examples\offline_demo.py           # spans now go to PostgreSQL

$env:LLMTRACE_TEST_PG_DSN = $env:LLMTRACE_DSN
python -m pytest -q                       # adds the PostgreSQL tests; they use temporary tables
```

```sql
SELECT start_time, type, name, model, input_tokens, output_tokens, cost_usd, status
FROM llm_spans ORDER BY start_time DESC LIMIT 20;
```

For PostgreSQL with a Grafana dashboard via Docker, see [infra/stage1](../infra/stage1/README.md).

## 6. Troubleshooting

| You see | Fix |
|---|---|
| `…/activate : The term … is not recognized` | Use `.\venv\Scripts\Activate.ps1` (SDK) or `.\.venv\Scripts\Activate.ps1` (chatbot) |
| `running scripts is disabled on this system` | Run once: `Set-ExecutionPolicy -Scope CurrentUser RemoteSigned` |
| `An Application Control policy has blocked this file` | Run tools through Python (`python -m pytest`, `python -m streamlit`, `python -m llmtrace`). For `psql`, use pgAdmin or VS Code |
| `failed to resolve host '…@localhost'` | The password has `@` or `#`: encode it (section 1) |
| `postgres does not know where to find the server configuration file` | PostgreSQL already runs as a Windows service; connect with a client instead of starting it |
| The prompt shows an environment you deleted | `deactivate`, then activate the new one |
| Traces page: steps "still being saved" | Press **Refresh** a second later |
