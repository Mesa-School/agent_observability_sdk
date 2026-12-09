# Usage guide: set up, run and test

This guide takes you from a fresh clone to a traced agent you can watch live. It covers:

- setting up the Python environments
- testing the SDK
- running the demo chatbot and watching its traces arrive in MongoDB
- using PostgreSQL
- the errors you are likely to meet, and their fixes

Commands are for **Windows PowerShell**. On macOS or Linux, see [the equivalents](#macos-and-linux).
Run every command from the folder named in the step.

## Contents

1. [What you need](#1-what-you-need)
2. [Get the code and settings](#2-get-the-code-and-settings)
3. [Set up the Python environments](#3-set-up-the-python-environments)
4. [Use the SDK in your own app](#4-use-the-sdk-in-your-own-app)
5. [Test the SDK](#5-test-the-sdk)
6. [Run the demo chatbot](#6-run-the-demo-chatbot)
7. [Watch traces arrive live](#7-watch-traces-arrive-live)
8. [Use PostgreSQL](#8-use-postgresql)
9. [What tracing costs your app](#9-what-tracing-costs-your-app)
10. [Troubleshooting](#10-troubleshooting)

## 1. What you need

| For | You need |
|---|---|
| The SDK and its tests | Python 3.10 or newer, and Git |
| The demo chatbot | A MongoDB connection string (MongoDB Atlas works) and an [OpenRouter](https://openrouter.ai) API key |
| Optional | PostgreSQL or MySQL, to store traces there instead |

You don't need Docker, except for the PostgreSQL + Grafana stack in [`infra/stage1`](../infra/stage1/README.md).

## 2. Get the code and settings

```powershell
git clone https://github.com/Mesa-School/agent_observability_sdk.git
cd agent_observability_sdk
Copy-Item .env.example .env
```

Open `.env` and fill it in. Git ignores `.env`, so your keys never reach GitHub.

| Setting | What it is | Default |
|---|---|---|
| `MONGO_CONNECTION_STRING` | Where the chatbot saves traces | required |
| `MONGO_DATABASE` | Database for the traces | `agent_observability` |
| `MONGO_COLLECTION` | Collection for the traces | `llm_spans` |
| `OPENROUTER_API_KEY` | Your OpenRouter key | required |
| `OPENROUTER_MODEL` | The model the agent uses | `google/gemini-3.7-flash` |
| `OPENROUTER_BASE_URL` | OpenRouter's API address | `https://openrouter.ai/api/v1` |
| `LLMTRACE_PROJECT` | The project name stored on every trace | `chatbot` |

**Passwords with special characters.** In any connection string written as a URL (`mongodb+srv://…`,
`postgresql://…`), these characters in a password must be encoded:

| Character | Write it as |
|---|---|
| `@` | `%40` |
| `#` | `%23` |
| `:` | `%3A` |
| `/` | `%2F` |
| `%` | `%25` |

For example, the password `My@pass#1` becomes `My%40pass%231`:

```
postgresql://postgres:My%40pass%231@localhost:5432/postgres
```

Leave the `@` before the host alone: it separates the password from the host.

## 3. Set up the Python environments

The SDK and the chatbot each have their own environment, so their packages don't mix:

| Folder | Environment folder | What's in it |
|---|---|---|
| `sdk/python` | `venv` | The SDK, its test tools and all database drivers |
| `examples/chatbot` | `.venv` | The chatbot: the SDK, OpenAI client, Streamlit, pandas |

**The SDK:**

```powershell
cd sdk\python
python -m venv venv
.\venv\Scripts\Activate.ps1
python -m pip install -e ".[dev,postgres,mysql,mongo]"
```

**The chatbot** (from the repo root):

```powershell
cd examples\chatbot
python -m venv .venv
.\.venv\Scripts\Activate.ps1
python -m pip install -r requirements.txt
```

**Switching environments.** When activation works, your prompt starts with `(venv)` or `(.venv)`.
Type `deactivate` before activating the other one.

**Without activating.** You can always call an environment's Python directly, for example
`.\venv\Scripts\python -m pytest`.

The SDK is installed in *editable* mode (`-e`), so changes to `sdk/python/src` take effect at once,
in both environments, without reinstalling.

## 4. Use the SDK in your own app

Install it from GitHub with the extra for your database (`postgres`, `mysql` or `mongo`):

```powershell
pip install "llmtrace[postgres] @ git+https://github.com/Mesa-School/agent_observability_sdk.git#subdirectory=sdk/python"
```

Then add three things to your app: a store, `init`, and `wrap`:

```python
import llmtrace
from llmtrace.stores import PostgresStore      # or MongoStore, MySQLStore, JsonlStore
from openai import OpenAI

store = PostgresStore.from_dsn("postgresql://user:password@localhost:5432/agent_observability")
store.migrate()                                  # creates the llm_spans table once
llmtrace.init(store=store, project="my-app")

client = llmtrace.wrap(OpenAI())                 # every call is now traced: model, tokens, cost, time
MODEL = "your-model-id"                          # any chat model your OpenAI account can use

@llmtrace.trace(type="agent")
def answer(question):
    return client.chat.completions.create(model=MODEL,
                                          messages=[{"role": "user", "content": question}])

with llmtrace.context(user_id="u_42", session_id="chat_7"):
    answer("Where is my order?")
```

By default, prompts, outputs and error messages are **not** stored, only timing, model, tokens, cost
and IDs. Pass `capture_content=True` to `init` to store them, and `mask=` to redact them first. The
[SDK README](../sdk/python/README.md) covers everything else: Anthropic, streaming, privacy, prices
and the other stores.

## 5. Test the SDK

From `sdk\python`, with `venv` active:

```powershell
python -m pytest -q
```

Everything should pass. The database tests are skipped until you point them at a database; currently
that's `93 passed, 11 skipped`. GitHub runs those skipped tests against real PostgreSQL, MySQL and
MongoDB on every push. See the repository's **Actions** tab.

**See what a trace looks like (no keys needed):**

```powershell
python examples\offline_demo.py
```

This runs a fake agent 5 times and writes 20 spans to `llmtrace-demo.jsonl`. Open the file: each line
is one step, with its timing, tokens and cost.

**Measure what tracing adds to each call:**

```powershell
python benchmarks\overhead_benchmark.py
```

**Check that content stays out by default.** Save this as `privacy_check.py` and run it with `python privacy_check.py`:

```python
import json
import llmtrace
from llmtrace.stores import JsonlStore

for capture in (False, True):
    llmtrace.init(store=JsonlStore("privacy-check.jsonl"), project="privacy-check",
                  capture_content=capture,
                  mask=lambda v: v.replace("jane@example.com", "[email]") if isinstance(v, str) else v)
    try:
        with llmtrace.span("lookup"):
            raise ValueError("no account for jane@example.com")
    except ValueError:
        pass
    llmtrace.shutdown()

for line in open("privacy-check.jsonl", encoding="utf-8"):
    print(json.loads(line)["error"])
```

You should see:

```
ValueError
ValueError: no account for [email]
```

The first line is the default: only the error type is stored. The second has content capture on, so
the message is stored, after the mask has hidden the email.

## 6. Run the demo chatbot

From `examples\chatbot`, with `.venv` active:

```powershell
python -m streamlit run app.py
```

Open http://localhost:8501. The app has three pages:

| Page | What it shows |
|---|---|
| **Chat** | Talk to the agent. Under each answer: its model calls, tools, tokens, cost and time, and a **Trace →** button |
| **Traces** | Every turn as a row. Click one to see its steps on a timeline, with each step's prompt, output, tokens and cost |
| **Costs** | Spend, calls, tokens, errors and latency over time, by model and by user |

These questions make the agent use its tools:

- "What is 18% of 2,450?" uses the calculator.
- "What time is it in Tokyo?" uses the clock.
- "Does tracing slow my app down?" searches the docs.

**Chat in the terminal instead:**

```powershell
python cli.py                                   # type questions; "exit" to stop
python cli.py "What is 17% of 2340?"            # one question, then exit
```

**Run the chatbot's tests** (no network, no API key; they use a fake OpenRouter and an in-memory MongoDB):

```powershell
python -m pytest -q
```

## 7. Watch traces arrive live

Open two terminals. In VS Code, press `Ctrl+Shift+5` to split the terminal. In both, go to
`examples\chatbot` and activate `.venv`.

| Terminal 1: the live log | Terminal 2: the chat |
|---|---|
| `python watch.py` | `python -m streamlit run app.py` or `python cli.py` |

Each line appears the moment that step is saved to MongoDB, while the agent is still working:

```
15:45:48.265    llm   chat google/gemini-3.7-flash          2,017 ms  212 in / 51 out  $0.000700  trace 16923637
15:45:48.266    tool  current_time                              1 ms  trace 16923637
15:45:50.207    llm   chat google/gemini-3.7-flash          1,941 ms  291 in / 64 out  $0.000916  trace 16923637
15:45:50.207  agent chat_turn                             3,959 ms  user demo-user  trace 16923637
```

| Part | Meaning |
|---|---|
| `15:45:48.265` | When the step finished, in your local time |
| indent | Not indented: the whole turn. Indented: a step inside it |
| `llm` / `tool` / `agent` | A model call / a tool the agent ran / the whole turn |
| `2,017 ms` | How long the step took |
| `212 in / 51 out` | Tokens sent to the model / tokens it wrote back, including its hidden reasoning |
| `$0.000700` | What the call cost, as reported by OpenRouter |
| `trace 16923637` | The turn's ID: lines with the same ID belong to the same turn |

A step is saved when it ends, so a turn's model calls and tools appear first, and the whole turn
(`chat_turn`) appears last. A typical turn: the model asks for a tool, the tool runs, then the model
writes the answer using the tool's result.

**See the same data in MongoDB Atlas:** cloud.mongodb.com → your cluster → **Browse Collections** →
database `agent_observability` → collection `llm_spans`. Each document is one step. To see one turn,
filter with `{ "trace_id": "<id>" }`. The full ID is on the Traces page.

## 8. Use PostgreSQL

### Connect

A local PostgreSQL install on Windows usually runs as a service (for example `postgresql-x64-18`) on
port 5432, so you don't start it yourself. To look at your data, use any of these:

- **pgAdmin 4**, installed with PostgreSQL: Start menu → pgAdmin 4 → Servers.
- **VS Code**, with the **PostgreSQL** extension by Microsoft: host `localhost`, port `5432`.
- **Python**, from the SDK's environment.

In these tools, type your password as it is. Encoding is only for connection strings (see
[section 2](#2-get-the-code-and-settings)). If `psql` is blocked on your machine, see
[Troubleshooting](#10-troubleshooting).

### Create a database for the traces

In pgAdmin: right-click **Databases** → **Create** → **Database** → name it `agent_observability`.

Or, from `sdk\python` with `venv` active, replacing `<password>` with your encoded password:

```powershell
$env:PG_ADMIN_DSN = "postgresql://postgres:<password>@localhost:5432/postgres"
python -c "import os, psycopg; psycopg.connect(os.environ['PG_ADMIN_DSN'], autocommit=True).execute('CREATE DATABASE agent_observability'); print('created')"
```

### Send traces to it

From `sdk\python`, with `venv` active:

```powershell
$env:LLMTRACE_DSN = "postgresql://postgres:<password>@localhost:5432/agent_observability"
python -m llmtrace migrate postgres          # creates the llm_spans table and its indexes
python examples\offline_demo.py              # 20 spans go to PostgreSQL instead of the JSONL file
```

`$env:` settings last only for the current terminal.

### Look at the traces

Run these in pgAdmin's Query Tool or the VS Code extension:

```sql
-- the latest steps
SELECT start_time, type, name, model, input_tokens, output_tokens, cost_usd, status
FROM llm_spans ORDER BY start_time DESC LIMIT 20;

-- spend by model
SELECT model, count(*) AS calls, sum(cost_usd) AS spend_usd
FROM llm_spans WHERE type = 'llm' GROUP BY model ORDER BY spend_usd DESC;

-- every step of one turn, in order
SELECT start_time, type, name, end_time - start_time AS took, cost_usd
FROM llm_spans WHERE trace_id = '<trace id>' ORDER BY start_time;
```

### Run the SDK's PostgreSQL tests

```powershell
$env:LLMTRACE_TEST_PG_DSN = "postgresql://postgres:<password>@localhost:5432/agent_observability"
$env:LLMTRACE_TEST_PG_COPY = "1"             # also test the COPY write mode
python -m pytest -q tests\test_postgres_store.py tests\test_infra.py
```

Each test creates its own temporary table (`llm_spans_<random>`) and drops it afterwards, so your
`llm_spans` table is left alone. The MySQL and MongoDB tests work the same way, with
`LLMTRACE_TEST_MYSQL_URL` and `LLMTRACE_TEST_MONGO_URL`.

### Dashboards

[`infra/stage1`](../infra/stage1/README.md) starts PostgreSQL and a ready-made Grafana dashboard with
Docker Compose. Grafana reads the same `llm_spans` table.

## 9. What tracing costs your app

When a step finishes, the SDK puts a small record in an in-memory queue and returns. A background
thread writes the queue to the database every 0.5–1 s. Your app never waits for the database:

| What | Measured on a Windows laptop |
|---|---|
| Time added to each step | about 5–25 µs (median), from `benchmarks\overhead_benchmark.py` |
| Time added to a whole chat turn | under 1 ms, against 2–5 s for the model calls |
| Step finished → visible in MongoDB Atlas | about 0.2–0.5 s, in the background |
| If the database is slow or down | Steps wait in the queue; if it fills up, new ones are dropped and counted. Replies are never delayed |

`llmtrace.stats()` shows the counters, including `pending`: steps still on their way to the
database. The chatbot shows them in the sidebar under **Exporter health**.

## 10. Troubleshooting

| You see | Why | Fix |
|---|---|---|
| `./venv/Scripts/activate : The term … is not recognized` | Wrong folder name, or the `.ps1` is missing | SDK: `.\venv\Scripts\Activate.ps1`. Chatbot: `.\.venv\Scripts\Activate.ps1` (note the dot) |
| `running scripts is disabled on this system` | PowerShell's script policy | Run once: `Set-ExecutionPolicy -Scope CurrentUser RemoteSigned` |
| `An Application Control policy has blocked this file` | Your organization's policy blocks some programs | Run tools through Python: `python -m pytest`, `python -m streamlit`, `python -m llmtrace`, not `pytest.exe`, `streamlit.exe` or `llmtrace.exe`. For `psql`, use pgAdmin, VS Code or Python |
| pandas fails to import on a locked-down Windows machine | Application Control blocked a pandas 3 file | `requirements.txt` already pins `pandas<3`; reinstall with it |
| `failed to resolve host '…@localhost'` | The password contains `@` or `#` | Encode them in the connection string: [section 2](#2-get-the-code-and-settings) |
| `postgres does not know where to find the server configuration file` | You ran the server program itself | PostgreSQL already runs as a Windows service; connect with a client instead ([section 8](#8-use-postgresql)) |
| The prompt still shows `(.venv)` after the folder was deleted | The old environment is still active in that terminal | `deactivate`, then activate the new one |
| `watch.py` prints nothing | It shows only steps saved after it started | Chat in another terminal. Check that `MONGO_DATABASE` and `LLMTRACE_PROJECT` match the chatbot's |
| `live updates unavailable … checking every second` | The MongoDB server doesn't support change streams (a standalone `mongod`) | Nothing to do: it checks for new steps every second instead |
| The Traces page says steps are "still being saved" | You opened it within a second of the reply | Press **Refresh** a moment later |
| Database tests show as `skipped` | No test database is configured | Set `LLMTRACE_TEST_PG_DSN`, `LLMTRACE_TEST_MYSQL_URL` or `LLMTRACE_TEST_MONGO_URL` ([section 8](#run-the-sdks-postgresql-tests)) |

## macOS and Linux

| Windows PowerShell | macOS / Linux |
|---|---|
| `Copy-Item .env.example .env` | `cp .env.example .env` |
| `.\venv\Scripts\Activate.ps1` | `source venv/bin/activate` |
| `.\venv\Scripts\python` | `venv/bin/python` |
| `$env:LLMTRACE_DSN = "…"` | `export LLMTRACE_DSN="…"` |
| `cd sdk\python` | `cd sdk/python` |

## More

- [SDK README](../sdk/python/README.md): the full API, privacy, cost and stores
- [Architecture](architecture.md): how it works inside, and what happens when things fail
- [Chatbot README](../examples/chatbot/README.md): how the demo agent is built
- [infra/stage1](../infra/stage1/README.md): PostgreSQL + Grafana with Docker
