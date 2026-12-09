# Stage 1: app + SDK → PostgreSQL ← Grafana

The smallest production setup: one PostgreSQL database holding the `llm_spans` table, and
Grafana reading it through a read-only role.

```bash
cp .env.example .env          # set real passwords
docker compose up -d
```

- **Grafana:** http://localhost:3000. Sign in as `admin` with `GRAFANA_ADMIN_PASSWORD`. The **LLM tracing** dashboard is the home page.
- **App connection string:** `postgresql://llmtrace:<POSTGRES_PASSWORD>@localhost:5433/llmtrace`
  (port 5433, so it does not clash with a local PostgreSQL)

```python
llmtrace.init(store=PostgresStore.from_dsn(os.environ["LLMTRACE_DSN"]), project="my-app")
```

The table is created at first start by `postgres/init/01-llm_spans.sql`, which is the output of
`python -m llmtrace ddl postgres`. The init scripts run only on an empty data volume. To change
the schema later, use `python -m llmtrace migrate postgres` or your own migration tool.

## Dashboard

| Panel | Shows |
|---|---|
| Spend, LLM calls, error rate, p95 latency | totals for the selected time range and projects |
| Spend by model, Tokens, LLM latency | over time. Tokens split into uncached input, cache reads, cache writes, output and reasoning; latency includes time to first token |
| Top users by spend | from `llmtrace.context(user_id=...)` |
| Recent traces → Spans in the selected trace | click a `trace_id` to list every span of that run in order |
| Recent errors, Unpriced models | what failed, and which models still need a price |

Panels read only `llm_spans`, filtered by `project_id` and `start_time`, so they use the table's
`(project_id, start_time)` index.

## Production notes

- **Retention.** Schedule `DELETE FROM llm_spans WHERE start_time < now() - interval '30 days'`
  (pg_cron, or a cron job). At high volume, partition the table by month and drop old partitions.
- **Backups and TLS.** Neither is configured here. Use your usual PostgreSQL backups. For a
  database on another host, set `sslmode=verify-full` in both the app DSN and
  `grafana/provisioning/datasources/llmtrace.yaml`.
- **Exposure.** Both ports listen on 127.0.0.1 only. Put Grafana behind your SSO or reverse proxy
  before opening it to a team.
- **When to move to stage 2.** Move when the write volume or retention outgrows one PostgreSQL
  instance, or when several teams or databases need the same spans. Stage 2 adds a queue
  (Kafka or Redpanda) and writer services that reuse the SDK's store adapters, and the
  application code does not change. It is not built yet.
