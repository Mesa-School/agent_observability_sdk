# Laravel Go: database, queue, concurrency, HTTP client and deployment features relevant to an llmtrace package

Method note: all Laravel Go facts below come from the official 0.x docs, which I downloaded as Markdown (`https://laravel.com/go/docs/0.x/<page>.md`) on 2026-12-10. Citations use the canonical HTML path `https://laravel.com/go/docs/<page>#<anchor>`. Laravel Cloud facts come from `https://laravel.com/cloud/docs/...` (also downloaded as `.md`). Where the docs say nothing, I list the point under Gaps.

## 1. Database: drivers, raw pool access, batch inserts, idempotent upserts, package migrations, JSON, separate connections

### Takeaway
Laravel Go supports only PostgreSQL, MySQL/MariaDB and SQLite. The docs never mention MongoDB. Everything is built on `database/sql`. `Pool()` gives you the underlying `*sql.DB`, and pgx is never mentioned. Batched idempotent writes are supported directly: `db.Rows` for raw multi-row inserts, query-builder `Insert(ctx, rows...)`, `InsertOrIgnore` (skip unique-index violations) and `Upsert`/`UpsertSet`. A package can ship migrations with `app.Migrations(...)`. There are `JSON`/`JSONB` columns (with `db.JSON[T]` on the Go side) and named connections selected with `db.Connection(ctx, name)` or opened at runtime with `db.Open`.

### Cited Findings
**Status and context**
- The docs say "Laravel for Go is currently in beta. Releases before 1.0 may include breaking changes to APIs and configuration." It requires "Go 1.27 or later." — [Installation](https://laravel.com/go/docs/installation); same warning on [Upgrading](https://laravel.com/go/docs/upgrading). The launch post (Taylor Otwell, Dec 2, 2026) calls the product "Laravel Go" and says it is "built directly on Go's standard `net/http` package and goroutines" — [Laravel blog](https://laravel.com/blog/introducing-laravel-for-go). The docs use both "Laravel for Go" and "Laravel Go".
- Each release bundles a `docs/upgrade.md` that lists breaking API changes, and apps ship an `upgrading-laravel-go` agent skill — [Upgrading](https://laravel.com/go/docs/upgrading).

**Drivers**
- "Built on Go's `database/sql`, Laravel provides first-party support for PostgreSQL, MySQL, MariaDB, and SQLite" — [Database](https://laravel.com/go/docs/database#introduction).
- Laravel picks the driver from the scheme of `DATABASE_URL`: `postgres://`, `mysql://`, `mariadb://`, `sqlite:`. New apps default to `DATABASE_URL=postgres://postgres@127.0.0.1/laravel` — [Database: Configuration](https://laravel.com/go/docs/database#configuration).
- Each driver is its own package, and the app lists the ones it uses in `laravel.Options.Drivers`, e.g. `Drivers: []db.Driver{postgres.Driver}`. The packages are `go.laravel.com/db/postgres` (`postgres.Driver`), `db/mysql` (`mysql.Driver`, for MySQL and MariaDB) and `db/sqlite` (`sqlite.Driver`, pure Go, no cgo). If a URL scheme has no listed driver, "your application stops when it starts" — [Database: Drivers](https://laravel.com/go/docs/database#drivers).
- PostgreSQL URLs take `psql` parameters such as `sslmode` and `connect_timeout`. MySQL/MariaDB URLs take "the options of Go's MySQL driver" (go-sql-driver/mysql) — [Driver options](https://laravel.com/go/docs/database#driver-options).
- Dialect constants: `db.Postgres`, `db.MySQL`, `db.MariaDB`, `db.SQLite`, checked with `db.From(ctx).Dialect()` — [Using more than one database](https://laravel.com/go/docs/database#using-more-than-one-database).
- MongoDB appears nowhere in the downloaded pages (database, queries, schema, migrations, models, redis, queues, cache, packages, deployment, testing). Laravel Cloud lists only managed MySQL, Postgres and Valkey — [Deployment: Laravel Cloud](https://laravel.com/go/docs/deployment#deploying-to-laravel-cloud).

**Pool and raw access**
- Each connection pools up to 10 open connections by default. Raise this with `DB_MAX_CONNECTIONS`, or with `MaxConnections` on a named `config.Connection`. "Laravel opens connections lazily on the first query, so an unreachable database does not prevent your application from starting." — [Defining more connections](https://laravel.com/go/docs/database#defining-more-connections).
- Raw API: `db.Select[T]`, `db.SelectOne[T]`, `db.Exec` (returns `sql.Result`), `db.Unprepared`, `db.Cursor[T]` (range-over-func streaming), `db.SelectSets`. `?` placeholders work everywhere, and on PostgreSQL Laravel renumbers them to `$1, $2…` — [Running queries](https://laravel.com/go/docs/database#running-queries).
- "A `*db.DB` has `ExecContext`, `QueryContext`, `QueryRowContext`, and `PrepareContext`… `db.From` returns the context's `*db.DB`. Inside `db.Transaction`, that `*db.DB` is the transaction." Also: "If a library needs a `*sql.DB`, the `Pool` method returns the underlying one. Queries on that `*sql.DB` skip Laravel's query listeners and never join a transaction." — [Using database/sql directly](https://laravel.com/go/docs/database#using-databasesql-directly).
- Errors: a failed query returns `*db.QueryError`, whose message contains the SQL but not the bound values. `db.IsNotFound`, `db.IsUniqueViolation(err)` and `db.FailureOf(err)` return one of `db.UniqueViolation`, `db.ForeignKeyViolation`, `db.CheckViolation`, `db.Deadlock`, `db.LockTimeout`, `db.ConnectionFailure`, `db.MissingDatabase`, `db.LostConnection`, `db.InvalidValue` — [Handling errors](https://laravel.com/go/docs/database#handling-errors).
- Transactions: `db.Transaction(ctx, func(ctx) error)`, `db.TransactionValue`, `db.TransactionWithAttempts(ctx, 3, fn)` (retries on deadlock or lock timeout), and `db.AfterCommit`. `db.Outside(ctx)` "returns a copy of the context whose queries run outside the transaction". `db.Concurrent(ctx)` is for goroutines inside a transaction. Held `AfterCommit` functions "live in memory, so they are lost if the process stops" — [Transactions](https://laravel.com/go/docs/database#transactions).
- Global query hook: `laravel.Options.QueryListener: func(ctx context.Context, q db.ExecutedQuery)`. `ExecutedQuery` has `SQL`, `Duration`, `Dialect` and `Connection`, with no bound values. The listener "runs before the query returns… so keep it fast". For `db.Open` connections, set `db.Config.Listener` instead — [Listening for queries](https://laravel.com/go/docs/database#listening-for-queries).

**Batch inserts**
- Raw multi-row insert: `db.Exec(ctx, "insert into users (name, email) values ?", db.Rows(users, "name", "email"))`. Items are structs or `db.Values`. "PostgreSQL and MySQL allow 65,535 parameters in one query, while SQLite allows 32,766. Insert a larger slice in chunks." — [Inserting many rows](https://laravel.com/go/docs/database#inserting-many-rows).
- Query builder: `db.Table("subscribers").Insert(ctx, rows...)` with `[]db.Values` that all have the same columns. The docs suggest `slices.Chunk(rows, 1000)` for large imports. "The query builder doesn't set timestamp columns like `created_at`." — [Query builder: Inserts](https://laravel.com/go/docs/queries#inserts).

**Idempotent writes**
- "To silently skip rows that would violate a unique index, use `InsertOrIgnore`. It returns how many rows it inserted": `inserted, err := db.Table("users").InsertOrIgnore(ctx, db.Values{...}, db.Values{...})` — [Inserts](https://laravel.com/go/docs/queries#inserts).
- `Upsert(ctx, rows []db.Values, uniqueBy []string, update []string)`. "The identifying columns must have a unique index. Pass `nil` as the last argument to update every column that isn't one of them." `UpsertSet(ctx, rows, uniqueBy, db.Values{"views": db.Raw("page_views.views + ?", db.Excluded("views"))})` computes updates from the existing row — [Upserts](https://laravel.com/go/docs/queries#upserts).
- `InsertUsing`, `InsertGetID`, and `InsertReturning`/`UpdateReturning`/`DeleteReturning` (PostgreSQL, SQLite, and MariaDB for inserts and deletes) — [Inserts](https://laravel.com/go/docs/queries#inserts); [Returning inserted IDs](https://laravel.com/go/docs/database#returning-inserted-ids).
- Raw SQL is not translated between engines ("Laravel does not translate raw SQL across database engines"), so dialect-specific SQL goes through `db.From(ctx).Dialect()` — [Using more than one database](https://laravel.com/go/docs/database#using-more-than-one-database).

**Schema and JSON**
- Column types include `JSON` and `JSONB` ("Only PostgreSQL distinguishes `JSONB`"), plus `UUID`, `ULID`, `Text`/`LongText`, `Decimal`, `Timestamp`, `Timestamps()`, `Binary` and `Vector(name, dims)`. On the Go side, `JSON`/`JSONB` maps to "Your own type in `db.JSON`, or `string` or `[]byte`". `UUID` maps to `uuid.UUID` from the standard library's `uuid` package — [Schema: Column types](https://laravel.com/go/docs/schema#column-types).
- GIN index on JSONB: `table.Index("attributes").Algorithm("gin")`. Composite indexes: `table.Index("user_id", "published_at")`, `table.Unique(...)` — [Schema: Indexes](https://laravel.com/go/docs/schema#creating-indexes).
- Go type: `db.JSON[T]` (value in `.V`), built with `db.NewJSON(v)`. Use `*db.JSON[T]` for nullable columns. It encodes to JSON as the inner value. Custom types can implement `driver.Valuer`/`sql.Scanner` — [JSON columns](https://laravel.com/go/docs/database#json-columns-and-types-of-your-own).
- Query-builder JSON paths: `WhereEq("options->language", "en")`, `WhereJSONContains`, `WhereJSONContainsKey`, `WhereJSONLength` — [Query builder: JSON columns](https://laravel.com/go/docs/queries#json-columns).
- Every `time.Time` is written in UTC and truncated to the connection precision (microseconds by default, `DB_TIME_PRECISION`). Use `numeric.Decimal` for exact decimals (cost/price) — [Time precision](https://laravel.com/go/docs/database#time-precision); [Dates, times, and decimals](https://laravel.com/go/docs/database#dates-times-and-decimals).

**Migrations (including package migrations)**
- A migration is `func(ctx context.Context) error`, registered as `db.Migration{Name: "2026_11_10_120000_create_posts_table", Run: createPostsTable}` in an `All` list. Options take `Migrations: migrations.All`. "`migrate` runs the migrations in name order". Duplicate names make `migrate` refuse to run — [Registering migrations](https://laravel.com/go/docs/migrations#registering-migrations).
- Packages: "Packages may ship their own migrations… and add them from their `Register` method": `app.Migrations(migrations.All...)`. "Running `migrate` in an application executes package and application migrations together in name order, and `laraveltest.RefreshDatabase` builds them into the test database too." — [Migrations: Package migrations](https://laravel.com/go/docs/migrations#package-migrations); [Packages: Migrations](https://laravel.com/go/docs/packages#migrations).
- Each migration and its `migrations` row run in one transaction. On MySQL/MariaDB, DDL auto-commits, so the docs advise one table change per migration. `NoTransaction: true` skips the transaction (for example, `table.Index("slug").Online()` for concurrent PG index builds) — [Migration structure](https://laravel.com/go/docs/migrations#migration-structure); [Running a migration without a transaction](https://laravel.com/go/docs/migrations#running-a-migration-without-a-transaction).
- "[P]ackages often ship migrations that need to run on whichever database an application uses… check the connection's dialect with `db.From(ctx).Dialect()`" — [Supporting several databases](https://laravel.com/go/docs/migrations#supporting-several-databases).
- `migrate --database reporting` runs migrations on a named connection, and each connection keeps its own `migrations` table. `migrate` holds a DB lock, so concurrent deploy runs are safe. In production use `./app migrate --force` — [Choosing a connection](https://laravel.com/go/docs/migrations#choosing-a-connection); [Running migrations in production](https://laravel.com/go/docs/migrations#running-migrations-in-production).
- Framework table helpers that can be passed as `Run`: `cache.CreateTables`, `feature.CreateTable`, `queue.CreateTables`, `session.CreateTable`, `workflow.CreateTables` — [Framework tables](https://laravel.com/go/docs/migrations#framework-tables).

**Separate connections**
- Named connections are defined in the app's `configure` func: `cfg.Database.Connections = map[string]config.Connection{"reporting": {URL: env.String("REPORTING_DATABASE_URL", ""), MaxConnections: 20}}`. They are used with `db.Connection(ctx, "reporting")`, which returns a context whose raw, builder, model and transaction calls all go to that connection. "A name that isn't in `cfg.Database.Connections` panics" — [Defining more connections](https://laravel.com/go/docs/database#defining-more-connections); [Using more than one database](https://laravel.com/go/docs/database#using-more-than-one-database).
- Runtime pools: `conn, err := db.Open(db.Config{URL: url, MaxConnections: 5}, postgres.Driver)`, then `ctx = conn.Context(ctx)`. The docs say to open once, reuse it, and `Close` when done — [Opening databases at runtime](https://laravel.com/go/docs/database#opening-databases-at-runtime).
- Per-connection `Init` statements (for example `set search_path ...`), `TimePrecision`, `WriteURL`, `ReadHosts`, `Sticky`. Read replicas come from `DB_READ_HOSTS`, and `db.Writer(ctx)` forces the primary — [Read and write connections](https://laravel.com/go/docs/database#read-and-write-connections).
- The `*laravel.Registrar` table of what a package can add has `Env()`/`Config()` (read-only), `Services`, `Migrations`, `Commands`, `Jobs`, `Schedule`, `Ticks`, `Features`, `Listeners`, stores and so on. It has no entry for database connections, `Drivers`, `QueryListener` or `HTTP` — [Packages: What a package can add](https://laravel.com/go/docs/packages#what-a-package-can-add).

### Inferences
- MongoDB and JSONL sinks would have to be the package's own code (for example the official Mongo Go driver held in a service). They would get none of Laravel's DB features (transactions, listeners, `RefreshDatabase`).
- The llmtrace pattern "idempotent batched insert keyed on span ID" maps to `db.Table("llm_spans").InsertOrIgnore(ctx, rows...)`, given a unique index or PK on `span_id`. Chunk below the parameter limit: with roughly 30 columns × 256 spans = 7,680 params, one batch fits well under 32,766 (SQLite). Rows can also be written raw with `db.Exec(ctx, "insert ... values ? on conflict (span_id) do nothing", db.Rows(spans, cols...))` on PG/SQLite, with a dialect switch to `insert ignore` on MySQL.
- Retry and circuit-breaker classification can key off `db.FailureOf(err)`: `ConnectionFailure`, `LostConnection`, `Deadlock` and `LockTimeout` are retryable, and `InvalidValue`/`CheckViolation` are not.
- Exporter writes should run with a context that is not inside a user transaction. Use `db.Outside(ctx)`, or the tick's own context, which is not in a transaction. Otherwise a rollback would drop spans, and on SQLite the writes would wait for the lock.
- A package cannot add a named connection itself, based on what the Registrar exposes. It can either (a) document that the app should add e.g. `"llmtrace"` to `cfg.Database.Connections` and read the name from an env var, or (b) `db.Open` its own pool from an `LLMTRACE_DATABASE_URL` env var. Option (b) still needs the app to compile the matching driver into `Options.Drivers` (or pass it to `db.Open` directly).
- Cost/pricing columns can use `table.Decimal(...)` with `numeric.Decimal`. Attributes, inputs and outputs can use `table.JSONB(...)` with `db.JSON[T]`, plus a GIN index on PG.

### Gaps
- No documented interface for writing a custom `db.Driver`, so a MongoDB driver in the `db` layer is not supported by the docs.
- The underlying PostgreSQL Go driver library (pgx, lib/pq or another) is not named, and there is no documented access to a pgx pool, only `*sql.DB` via `Pool()`.
- The exact SQL that `InsertOrIgnore` emits per dialect is not documented (`ON CONFLICT DO NOTHING` / `INSERT IGNORE` / `INSERT OR IGNORE` is likely but unconfirmed). Nor is whether MySQL's `INSERT IGNORE` also swallows non-unique errors.
- The docs do not say whether queries on `Pool()` produce tracing spans (they only say such queries skip listeners and transactions).

## 2. Models: typed models and `model.Query[T]()`; does a span table fit as a model?

### Takeaway
Models are plain structs with an `ID` field. They get conventions-based table and column names, typed queries (`model.Query[T]()`), and bulk `model.InsertMany` and `model.Upsert` that skip hooks and events. A span table can be a model with a `uuid.UUID` or string PK. But there is no model-level "insert or ignore", and hooks and events add nothing for an exporter, so the raw query builder (`InsertOrIgnore`) fits the write path better. Models could serve the read side (CLI or dashboard).

### Cited Findings
- "A model is a Go struct with an `ID` field and a field for each column." The table name is the snake-case plural (override with `TableName() string`), columns are snake case (override with a `db:"..."` tag), and `db:"-"` marks non-columns — [Models: Declaring models](https://laravel.com/go/docs/models#declaring-models).
- Primary keys: integer keys come from the DB. A `uuid.UUID` key gets "a time-ordered version 7 UUID when zero" on `Create`, `FirstOrCreate`, `InsertMany` and `Upsert`. A `string` tagged `db:",uuid"` or `db:",ulid"` is generated, and a plain `string` "Must be provided explicitly" — [Primary keys](https://laravel.com/go/docs/models#primary-keys).
- `CreatedAt`/`UpdatedAt` are set automatically on `model.Create`. Raw `db.Table` queries do not set them — [Timestamps](https://laravel.com/go/docs/models#timestamps).
- Queries: `model.Query[models.Post]().WhereEq(...).OrderBy(...).Get(r)`, plus `model.Find`, `FindMany`, `Sole`, `Pluck[T]`, `Count`, `Sum[T]`, `Exists` — [Retrieving models](https://laravel.com/go/docs/models#retrieving-models).
- `model.CreateMany` inserts a slice in one transaction and runs hooks and events. "For bulk imports… use `model.InsertMany` instead. It executes multi-row `INSERT` statements without reading generated keys back, and skips hooks and events." — [Creating many models](https://laravel.com/go/docs/models#creating-many-models).
- `model.Upsert(ctx, products, []string{"sku"}, "name", "price")`: identifying columns need a unique index. On conflict it updates the listed columns plus `updated_at`, or "every non-identifying column except `id` and `created_at` when no update columns are passed". "Like `InsertMany`, `Upsert` does not populate generated IDs or run hooks and events." — [Upserts](https://laravel.com/go/docs/models#upserts).
- Hooks and events never run for `model.Upsert`, `model.InsertMany`, or `Update`/`Delete` on a query — [Which writes run hooks and events](https://laravel.com/go/docs/models#which-writes-run-hooks-and-events).
- The launch post says "Every column and relationship name is checked against the model's fields when you build the query, panicking during tests with the list of valid names if you mistype one" — [Laravel blog](https://laravel.com/blog/introducing-laravel-for-go).
- Strict mapping: "When a model or a query builder query reads every column, a field without a column is an error" — [Mapping rows to structs](https://laravel.com/go/docs/database#mapping-rows-to-structs).

### Inferences
- The write path is append-only and must be idempotent, with no hooks. `db.Table(...).InsertOrIgnore` is the right primitive, since `model.Upsert` always updates on conflict and there is no documented model-level do-nothing mode.
- A `models.Span` struct with `TableName() string { return "llm_spans" }` would still help typed reads (for example `model.Query[llmtrace.Span]().WhereEq("trace_id", id).Get(ctx)`) in package commands. Strict column mapping means the struct must stay in sync with the migration.

### Gaps
- The docs do not say whether a model can be bound to a named connection declaratively. Models follow the context (`db.Connection(ctx, ...)`), and I found no per-model connection method.

## 3. Concurrency and tasks: `task.*`, `r.Background`, ticks, and an app-lifetime worker facility

### Takeaway
Post-response background work (`r.Background` / `laravel.Background`) outlives the request. A graceful server shutdown waits for it up to `SERVER_SHUTDOWN_TIMEOUT` (default 20 s), but it has no retry and a crash loses it. The app-lifetime facility a package can use is **ticks**: `laravel.Tick{Name, Every, Run, RunOnShutdown, When, Jitter, Immediately}`, registered by packages with `app.Ticks`. Ticks run inside every server, queue worker and opted-in long-running command, and a `RunOnShutdown` tick runs one last time after in-flight work finishes. This matches llmtrace's batch-and-flush exporter closely.

### Cited Findings
- `task` package: "Each function you pass receives a context that carries the caller's application, logged-in user, and trace… A panic in the function comes back to you as an error… where a panic in a goroutine of your own ends the whole process." — [Tasks: Introduction](https://laravel.com/go/docs/tasks#introduction).
- APIs: `task.Run(ctx, fns...)` (first error cancels the rest), `task.Both(r, f1, f2)` returns `(a, b, err)`, `task.NewGroup(r)` with `g.Go`/`g.Wait`, `task.First` (race), `task.Map(ctx, items, limit, fn)`, `task.Each(ctx, items, limit, fn)`, `task.Timeout(ctx, d, fn)` (`*task.TimeoutError`, which becomes a 504), `task.Sleep(ctx, d)` (returns early when the context ends, e.g. on server shutdown), and `task.Go(ctx, fn)` returning `*task.Task` with `Wait()` — [Tasks](https://laravel.com/go/docs/tasks#running-work-concurrently).
- `task.Go`: "The function's context ends when the request does. If you never call `Wait`, the function still runs, but the server doesn't wait for it when it shuts down." — [Starting a task](https://laravel.com/go/docs/tasks#starting-a-task).
- `r.Background(func(ctx context.Context) error {...})`: "The work's context carries the application, but not the request's cancellation or transaction, so the work carries on once the response has been sent… Laravel reports the work's error or panic… Inside a transaction, the work starts once the transaction commits." Also: "During a graceful shutdown, the server waits for background work in progress, up to `SERVER_SHUTDOWN_TIMEOUT`. Commands and jobs start background work by passing their `ctx` to `laravel.Background`, and a command waits for its background work before the process exits." — [Background work](https://laravel.com/go/docs/tasks#background-work).
- Warning: "Background work isn't a replacement for a queue. Nothing retries it when it fails, and a crash loses the work that hasn't finished." — [Background work](https://laravel.com/go/docs/tasks#background-work). The context guide adds: "a crash or a deploy that outlasts the shutdown timeout loses it". In tests, "a request returns only once the background work it started has finished" — [Context: Background work](https://laravel.com/go/docs/context#background-work).
- `r.OnFinish(func())` runs after the response is sent. "The request's context has ended… and the connection stays busy until they return, so keep `OnFinish` for quick cleanup" — [Running work after the response](https://laravel.com/go/docs/context#running-work-after-the-response).
- **Ticks**: "A tick runs a function at an interval inside each running server process and each queue worker." Example:
  ```go
  Ticks: []laravel.Tick{{
      Name: "flush-view-counts", Every: 10 * time.Second,
      When: func(host laravel.Host) bool { return host.IsServer() },
      Run: flushViewCounts, RunOnShutdown: true,
  }}
  ```
  "A package adds ticks with `app.Ticks` in its `Register` method." "The interval counts from when the previous tick finishes, so ticks never overlap." Fields: `Name`, `Immediately`, `Jitter` (must be < `Every`), `RunOnShutdown` ("Runs the tick one final time when the process stops, after the requests, jobs, and background work in progress finish, so what they buffered isn't lost"), and `When`. Tick errors and panics are reported and "the next tick runs as usual" — [Ticks](https://laravel.com/go/docs/tasks#ticks).
- Where ticks run: "Ticks run in `serve`, in every queue worker (`queue:work`), and in long-running console commands that implement `WithTicks() bool`. Other commands, the scheduler, and tests don't run them on their own." "Every matching process runs every tick independently." — [Ticks](https://laravel.com/go/docs/tasks#ticks).
- Host detection: `host.IsServer()`, `host.IsWorker()` (with `host.Connection`, `host.Queues`), `host.IsCommand()` (`host.Command`), and `laravel.CurrentHost(ctx)` "returns `false` in one-off console commands and tests" — [Choosing where ticks run](https://laravel.com/go/docs/tasks#choosing-where-ticks-run).
- Tests run a tick by hand with `client.Tick("flush-view-counts")`. Under `RefreshDatabase`, the tick's queries run in the client's transaction — [Testing ticks](https://laravel.com/go/docs/tasks#testing-ticks).
- Shutdown order: "it stops accepting new connections, closes open event streams, and waits up to `SERVER_SHUTDOWN_TIMEOUT` (20 seconds by default) for requests, ticks, and background work to finish before running ticks marked `RunOnShutdown`." — [Lifecycle: Shutting down](https://laravel.com/go/docs/lifecycle#shutting-down).
- Services are built once (`laravel.BuildServices(services.New)`), shared by every request, job, listener and command, and "must therefore be safe to call from several goroutines at once" — [Services](https://laravel.com/go/docs/services).
- Tracing: each tick and each `background` task gets its own span (span names: the tick's name / `background`) — [Tracing: What's traced](https://laravel.com/go/docs/tracing).

### Inferences
- A direct port of llmtrace: a concurrency-safe in-memory bounded buffer held as a package service (`app.Services`). The request path only appends. A tick (`Every: time.Second`, `RunOnShutdown: true`, `Jitter` small, `When` returning true for server, worker and command hosts) drains up to 256 spans per batch and does the batched insert. The 256-span size trigger would need extra code, such as a goroutine signalled from the buffer, or `laravel.Background` started when the buffer crosses the threshold.
- Ticks do not run in one-off console commands, `schedule:run`, or tests. Spans recorded there need an explicit flush, for example at the end of a package-provided command wrapper or via `laravel.Background(ctx, flush)`, which a command waits for before exiting. In tests, call `client.Tick(name)` or flush directly.
- The tick's own DB writes will appear as query spans under a tick span if the app exports OTEL traces. That is harmless but adds noise.

### Gaps
- Not documented: whether the `RunOnShutdown` final run is bounded by `SERVER_SHUTDOWN_TIMEOUT` or by anything else, or whether a queue worker waits for `laravel.Background` work started inside jobs before exiting on SIGTERM. The docs only state this for the server and for commands.
- No documented generic "start a goroutine for the app's lifetime" hook other than ticks and long-running commands.

## 4. Queues: drivers, job API, batching; is the app queue a sensible span transport?

### Takeaway
Queues offer `database`, `redis`, `sqs`, `cloud`, `sync` and `discard` drivers behind one API (`queue.Dispatch`, `queue.Bulk`, `queue.NewBatch`). Jobs are JSON-serialized structs with `Handle(ctx) error`. Durable, retried delivery costs a jobs-table row or SQS message per job and needs a running worker, which on Laravel Cloud may scale to zero. Sending every span through the queue would at least double write volume. An in-process exporter (tick) is the natural fit. The queue could serve as an optional durability path for whole batches.

### Cited Findings
- "Laravel provides one queueing API across your database, Redis, Amazon SQS, and Laravel Cloud's managed queues… Each job is a struct with a `Handle` method that runs when a worker started with `laravel queue:work` picks it up." "For quick work that you can afford to lose in a crash, `r.Background` runs in the current process without a queue." — [Queues: Introduction](https://laravel.com/go/docs/queues#introduction).
- Drivers: `database` (`jobs` table), `redis`, `sqs`, `cloud`, `sync` ("Runs each job as soon as you dispatch it, in the current process"; the default in tests) and `discard`. The default is `database`, or `sync` when there is no `DATABASE_URL` — [Configuration](https://laravel.com/go/docs/queues#configuration); [Drivers](https://laravel.com/go/docs/queues#drivers).
- Env vars: `QUEUE_CONNECTION`, `DB_QUEUE_CONNECTION`, `DB_QUEUE_TABLE`, `DB_QUEUE`, `REDIS_QUEUE_CONNECTION`, `REDIS_QUEUE`, `DB_QUEUE_FAILED_*`. Tables come from `queue.CreateTables(ctx)` (`jobs`, `failed_jobs`, `job_batches`, `job_batch_jobs`) — [The jobs table](https://laravel.com/go/docs/queues#the-jobs-table).
- SQS messages are limited to 1 MiB, with overflow to cache via `SQS_OVERFLOW_ENABLED`. Cloud managed queues "are backed by SQS" and "scale automatically", and failed jobs live in the Cloud dashboard rather than `failed_jobs` — [Amazon SQS](https://laravel.com/go/docs/queues#amazon-sqs); [Laravel Cloud](https://laravel.com/go/docs/queues#laravel-cloud).
- Job API: "A job is a struct with a `Handle(ctx context.Context) error` method." Job types must be listed (`jobs.All`, or `app.Jobs(...)` for packages). "Because the queue stores a job's exported fields as JSON until a worker runs it, a job should carry plain data." The dispatcher's log values are carried into the job's `ctx` — [Creating jobs](https://laravel.com/go/docs/queues#creating-jobs); [Packages: Commands and scheduled tasks](https://laravel.com/go/docs/packages#commands).
- Dispatch: `queue.Dispatch(ctx, job)` returns `queue.JobID`. Builders: `queue.OnConnection(...)`, `OnQueue`, `Delay`, `DelayUntil`. Inside a transaction, the dispatch waits for the outermost commit and is discarded on rollback — [Dispatching jobs](https://laravel.com/go/docs/queues#dispatching-jobs).
- Bulk: `queue.OnQueue("notifications").Bulk(r, jobsSlice)` "sends them in as few backend requests as possible". "If pushing fails partway through, earlier jobs may already be queued." — [Dispatching jobs in bulk](https://laravel.com/go/docs/queues#dispatching-jobs-in-bulk).
- Batches: `queue.NewBatch(jobs...).Name(...).Then(job).Catch(job).Dispatch(r)` returns a `queue.BatchID` — [Job batches](https://laravel.com/go/docs/queues#job-batches).
- Retries: `JobOptions() queue.Options{Queue, Tries, Backoff []time.Duration, Timeout, RetryFor, MaxErrors, DebounceFor, MaxWait, FailWhenMissingModels}`. Defaults: `Tries` 1, `Timeout` 60 s — [Retries and timeouts](https://laravel.com/go/docs/queues#job-options).
- Job middleware is per job (`Middleware() []queue.Middleware`; a middleware is `func(ctx, next func(ctx) error) error`). The docs show no global, all-jobs middleware — [Job middleware](https://laravel.com/go/docs/queues#job-middleware).
- Worker: `queue:work [CONNECTION] --queue=high,default --concurrency=N --sleep --max-jobs --max-time --stop-when-empty`. On SIGTERM it "stops claiming new jobs and waits for in-flight jobs to finish". A killed worker's jobs are reclaimed "roughly a minute later" — [Running the worker](https://laravel.com/go/docs/queues#running-the-worker); [Running workers in production](https://laravel.com/go/docs/queues#running-workers-in-production).
- Events: `queue.JobProcessed` (`Duration`, `Outcome`, `Job queue.JobInfo{ID, Name, Connection, Queue, Attempt}`) and `queue.JobFailed` (`Err`). "The `sync` connection and `DispatchSync` don't dispatch these events." — [Events](https://laravel.com/go/docs/queues#events).
- Packages can add a queue backend: `app.QueueConnection`, implementing `queue.Driver` and `queue.Reserved` — [Writing a driver](https://laravel.com/go/docs/queues#writing-a-driver).
- Cloud workers "may scale down to zero" when queues are idle. "Queued jobs do not wake a sleeping environment" unless you use managed queues or an always-awake worker cluster — [Running workers on Laravel Cloud](https://laravel.com/go/docs/queues#laravel-cloud-workers); [Cloud: Compute, Scale to zero](https://laravel.com/cloud/docs/compute).

### Inferences
- Routing spans through the queue means each span batch is serialized to JSON, written to `jobs` (or SQS), read back by a worker, and then written to the spans table. That is at least two writes per batch, and it requires the app to run a worker. In tests (`sync`), the export would run inline on the request path, which breaks llmtrace's "only an append on the request path" rule.
- A reasonable split: the in-process tick exporter is the default, and an optional mode dispatches one `ExportSpans{Spans []SpanRow}` job per batch for durability across crashes. Job retries (`Tries`, `Backoff`) and the idempotent `InsertOrIgnore` make redelivery safe. SQS's 1 MiB limit caps batch payloads unless overflow is enabled.
- `queue.JobProcessed`/`JobFailed` listeners (via `app.Listeners`) could add job-level spans, but they do not fire on `sync`.

### Gaps
- The `database` queue driver's polling and locking cost at high job rates is not quantified in the docs.

## 5. Workflows: how they work and whether they emit trace data

### Takeaway
Workflows are durable, replay-based state machines that run on the existing queue workers. Each advance is a queued job that re-runs `Handle` from the top and returns saved step results. Laravel already emits OTEL spans: `workflow <name>` per advance and `step <name>` per try. Because `Handle` is replayed, an LLM-tracing SDK must only record spans inside step functions, never in `Handle` itself.

### Cited Findings
- API: `func (o OnboardUser) Handle(run *workflow.Run) error`, with `run.Do(name, fn)`, `run.Step(name, fn) (T, error)`, `run.Sleep(d)`, waits and tokens, and `run.Go` for parallel steps. A workflow can return `(T, error)` as its output — [Workflows](https://laravel.com/go/docs/workflows#introduction); [Defining workflows](https://laravel.com/go/docs/workflows#defining-workflows).
- "Each advance of a run is a queued job. The worker calls `Handle` from the top, returns the recorded result of every step that already ran, and runs the first step that hasn't." Sleeps and waits suspend the run with no worker held — [How a run advances](https://laravel.com/go/docs/workflows#how-a-run-advances).
- Setup: needs a queue connection that can delay jobs (`database`, `redis`, `sqs`). Register with `Workflows: workflows.All` (packages: `app.Workflows`). Storage is `workflow.CreateTables` (`workflow_runs`, `workflow_steps`, `workflow_waits`, `workflow_resumes`, `workflow_attributes`). `DB_WORKFLOW_CONNECTION` and `WORKFLOW_STORE` (`database`, `memory` in tests, or custom via `app.WorkflowStore`) — [Setup](https://laravel.com/go/docs/workflows#setup).
- Step results go through JSON on every advance. Step names must be unique within a run — [Steps](https://laravel.com/go/docs/workflows#steps).
- Step retries default to 3 tries (backoff 10 s, then 1 min). Options: `workflow.Tries`, `workflow.Backoff`, `workflow.Timeout`, `workflow.RetryAfter`/`RetryAt` — [Retries and timeouts](https://laravel.com/go/docs/workflows#retries-and-timeouts).
- Rules: "`Handle` runs from the top on every advance… Do all I/O inside steps… Read the time and random values inside steps. `run.ID()` and `run.StartedAt()` return the same values on every advance… Deferred functions in `Handle` still run, so don't defer work that should happen once." — [Rules for Handle](https://laravel.com/go/docs/workflows#rules-for-handle).
- Events: `workflow.RunCompleted`, `workflow.RunFailed` (`RunID`, `Err`), `workflow.RunCancelled` (`Reason`) — [Events](https://laravel.com/go/docs/workflows#events).
- Tracing: "Each advance of a run gets a tracing span named after the workflow (like `workflow orders.checkout`), and each try of a step gets a child span (like `step charge card`). The spans record the run's ID, the step's name, and the try's number. A span is marked failed when its advance or try fails. When a request starts or resumes a run, the advance it queues continues the request's trace." — [Events](https://laravel.com/go/docs/workflows#events).

### Inferences
- For agent-like workflows, llmtrace could use `run.ID()` as a stable session or trace grouping key across advances and record LLM/tool spans inside step functions, where each try runs exactly once per attempt. A span emitted in `Handle` outside a step would be duplicated on every advance.
- Retried step tries would naturally become separate span rows with distinct span IDs. Idempotency keyed on span ID does not merge them, which is correct.

### Gaps
- The docs do not say whether the workflow and step span IDs or trace IDs are exposed through a public API from the step `ctx` (relevant for linking llmtrace spans to Laravel's OTEL spans). The tracing and context researcher should confirm.

## 6. HTTP client: API and hooks for capturing outbound LLM calls

### Takeaway
`go.laravel.com/httpclient` (built on `net/http`) is app-wide. The app sets `laravel.Options.HTTP: func(*httpclient.Client) *httpclient.Client` and can add `BeforeSending(func(*http.Request) error)` / `AfterResponse(func(*httpclient.Response))` hooks, or a custom `Transport(http.RoundTripper)`. This is a generic interception point, but only for calls made through Laravel's client, and the docs show it configured by the app, not by packages. Official vendor SDKs that bring their own `http.Client` bypass it.

### Cited Findings
- "The client lives in the `httpclient` package and is built on `net/http`." Calls look like `httpclient.Get(ctx, url)`, `Post`, `Put`, `Patch`, `Delete`, `Head`, `Send(ctx, method, url)`. "The context carries your application's client, so your settings and your tests' fakes apply to every request." — [HTTP Client](https://laravel.com/go/docs/http-client#making-requests).
- `*httpclient.Response` fields are `Status`, `Header`, `Body`, `URL`. Methods: `Successful()`, `Failed()`, `Text()`, `JSON[T]()`, `EnsureSuccessful()`. JSON helpers: `GetJSON[T]`, `PostJSON`… — [Responses](https://laravel.com/go/docs/http-client#responses).
- Reusable templates: `httpclient.BaseURL(...).Token(...).AcceptJSON().EnsureSuccessful()`, stored in services. "Start the template from a function of the `httpclient` package… rather than from `httpclient.New`… so your tests can still fake them." — [Base URLs and reusable clients](https://laravel.com/go/docs/http-client#base-urls-and-reusable-clients).
- Streaming: `Stream(ctx, method, url)` returns the raw `*http.Response`, and `httpclient.Events(res.Body)` iterates SSE events (`event.Data`, `event.JSON[T]()`). The docs' example streams an OpenAI chat completion — [Streaming responses](https://laravel.com/go/docs/http-client#streaming-responses); [Server-sent events](https://laravel.com/go/docs/http-client#server-sent-events).
- Global config: "Every request your application sends… goes through your application's client." Defaults: 30 s timeout, 10 s connect timeout, 10 redirects, `User-Agent: Laravel-Go/<ver>`. Configured as:
  ```go
  HTTP: func(client *httpclient.Client) *httpclient.Client {
      return client.Timeout(10*time.Second).
          BeforeSending(func(req *http.Request) error { ...; return nil }).
          AfterResponse(func(res *httpclient.Response) { ... })
  },
  ```
  "`BeforeSending` hooks run in the order you added them, before each attempt is sent… `AfterResponse` hooks see every response that comes back, including the response to each retried attempt and faked responses in tests. If a hook signs the body, read the body with `req.GetBody`." — [Configuring the client](https://laravel.com/go/docs/http-client#configuring-the-client).
- "`Transport` also takes any `http.RoundTripper` that wraps another, like one that records metrics." "A client with a transport of its own keeps its own connections" — [Transport options](https://laravel.com/go/docs/http-client#transport-options).
- Retries: `Retry(n, waits...)`, `RetryWhen`, `TotalTimeout`, and honoring `Retry-After` on 429/503 — [Retries](https://laravel.com/go/docs/http-client#retries).
- Logging and tracing: each request logs a debug line (method, URL, status, `duration_ms`). URLs drop credentials and query strings. "When you export traces, each request and its retries form one span. Each attempt sends the W3C `traceparent` header" — [Logging](https://laravel.com/go/docs/http-client#logging).
- Fakes: "The fake answers requests sent with Laravel's HTTP client. It doesn't fake libraries that make their own requests, like an SDK with its own `http.Client`." — [Faking responses](https://laravel.com/go/docs/http-client#faking-responses).
- The Registrar table has no `HTTP` entry, so packages cannot set it according to the docs — [Packages: What a package can add](https://laravel.com/go/docs/packages#what-a-package-can-add).

### Inferences
- Generic capture options: (a) the app adds one line to `Options.HTTP` that calls an llmtrace helper (e.g. `llmtrace.InstrumentHTTP(client)`). That helper adds `BeforeSending` (stash request body via `req.GetBody`, start time) and `AfterResponse` (status, usage from body), filtered on host (`api.openai.com`, `api.anthropic.com`, `openrouter.ai`). (b) llmtrace exports an `http.RoundTripper` wrapper that users pass both to `httpclient.Transport(...)` and to vendor SDKs' `http.Client` options. Option (b) also covers streaming (`Stream`), where `AfterResponse` sees a response whose body is still streaming.
- `AfterResponse` receives only `*httpclient.Response`. Correlating it with the request (timing, request body) would need state carried from `BeforeSending`, for example a header or a map keyed by request. A RoundTripper sees both sides directly.

### Gaps
- The docs do not say whether `AfterResponse` fires for `Stream` requests, or whether `*httpclient.Response` exposes the originating request or elapsed time.
- No documented way for a package to wrap the app's HTTP client from `Register`.

## 7. Cache, rate limiting, feature flags and lottery: sampling and content-capture toggles

### Takeaway
`lottery.Odds(w, n).Draw(ctx)` gives per-call random sampling that tests can control with `laraveltest.Lottery(lottery.AlwaysWin|AlwaysLose|Fix(...))`. Feature flags (`feature.Define`, stored per scope in the DB) give sticky, per-user or app-wide toggles, and packages can register them with `app.Features`. Both suit sampling and content-capture switches. The `rate` package and cache counters can cap span volume per key.

### Cited Findings
- Lottery: "Define a lottery with `lottery.Odds(wins, outOf)` and call `Draw`, which returns `true` when the draw wins. `Draw` takes a context… so that a test can decide the draw's result." "Every call to `Draw` is a new draw" — [Lottery](https://laravel.com/go/docs/lottery#drawing).
- Test control: `laraveltest.Lottery(lottery.AlwaysWin)`, `lottery.AlwaysLose`, `lottery.Fix(true, false)`. These decide every draw in the test's app, including the session-cleanup and feature-flag draws — [Lottery: Testing](https://laravel.com/go/docs/lottery#testing).
- Feature flags: "a feature is a Go function that decides the feature's first value for a user, a team, or the whole application. Laravel stores that value". Stores: `FEATURE_STORE` = `database` (default, `features` table via `feature.CreateTable`), `memory`, or a package store. `DB_FEATURE_CONNECTION`, `DB_FEATURE_TABLE` — [Feature Flags](https://laravel.com/go/docs/feature-flags#configuration).
- Example sampling flag: `feature.Define("new_api", func(ctx, user *models.User) (bool, error) { return user.IsStaff || lottery.Odds(1, 100).Draw(ctx), nil })`. App-wide flags use `feature.Global` and are checked with `feature.Active(r, flag)`. Scoped flags use `feature.For(user).Active(r, flag)` / `.Value(r, flag)` (rich values stored as JSON). Values are cached in memory per request — [Defining features](https://laravel.com/go/docs/feature-flags#defining-features); [Checking features](https://laravel.com/go/docs/feature-flags#checking-features).
- Packages: `app.Features(NewPicker)`. Names should start with the package name, because "two flags with the same name stop the application from starting". Tests pin values with `feature.Fake(client.Context(), flag, true)` — [Packages: Feature flags](https://laravel.com/go/docs/packages#feature-flags); [Testing: Fakes](https://laravel.com/go/docs/testing#fakes).
- Cache: stores are `memory` (default when `CACHE_STORE` is unset), `database` (new apps; `cache`/`cache_locks` tables), `redis` (works with Valkey) and `failover` (default `database,memory`). APIs include `cache.Get`, `Put`, `Remember`, `Flexible`, `IncrementOrAdd(ctx, key, n, ttl)`, `Increment`, `Lock`, `Use(store)` — [Cache](https://laravel.com/go/docs/cache#configuration); [Counters](https://laravel.com/go/docs/cache#counters).
- Rate limiting: `rate.Attempt(ctx, key, rate.PerMinute(5), rate.PerDay(100))` returns a `rate.Quota` or `*rate.TooManyAttemptsError`. Also `rate.Check`, `rate.Hit`, `rate.Clear`, `rate.PerSecond`. It works outside requests (jobs, middleware) — [Rate Limiting: Limiting your own code](https://laravel.com/go/docs/rate-limiting#limiting-your-own-code).
- The framework's own OTEL sampling uses `OTEL_TRACES_SAMPLER=parentbased_traceidratio` and `OTEL_TRACES_SAMPLER_ARG` — [Tracing: Sampling](https://laravel.com/go/docs/tracing#sampling).

### Inferences
- Head sampling per trace: `lottery.Odds(1, N).Draw(ctx)` at trace start, kept in context. This is deterministic in tests through `laraveltest.Lottery`.
- Content capture (prompt/response bodies): a `feature.Global` flag (e.g. `llmtrace.capture_content`) gives a runtime-switchable, DB-persisted toggle. Per-tenant or per-user capture uses scoped flags. Env-var config via `app.Env()` stays the simplest static default.
- A flag check reads the store (DB) on first use per request/job, which adds a query to the request path unless it is evaluated lazily or cached.

### Gaps
- The docs give no guidance on feature-flag check cost or cross-request in-memory caching beyond "keeps each value in memory for the rest of the request".

## 8. Processes, task scheduling and console: long-lived workers and package-registered cleanup jobs

### Takeaway
`laravel dev` runs the server, queue worker and Vite together. In production, the binary's `queue:work` and `schedule:run` (cron each minute) or Cloud's built-in scheduler run beside `./app`. A package can register scheduled retention or cleanup work with `app.Schedule(...)`, plus `app.Jobs(...)` for queued tasks and `app.Commands(...)` for CLI commands such as printing or applying DDL. `OnOneRunner()` keeps multi-server schedules from running twice. Long-running custom commands implement `LongRunning() bool` and `WithTicks() bool`.

### Cited Findings
- Dev: "`laravel dev` for running your server, queue worker, and Vite together"; saving `.go`, `go.mod`, `go.sum` or `.env` rebuilds and restarts the server and worker. Individual scripts: `npm run dev:server`, `dev:queue`, `dev:vite` — [Development](https://laravel.com/go/docs/development). The queues guide instead says `npm run dev` "starts your web server, queue worker, scheduler, and Vite dev server together" — [Queues: Running the worker](https://laravel.com/go/docs/queues#running-the-worker). The two pages disagree on whether the scheduler is included and on the command name.
- Schedule definition: `func Schedule(ctx context.Context, s *schedule.Schedule) { s.Call("prune-recent-users", func(ctx context.Context) error {...}).Daily() }`. Other forms: `s.Command("reports:generate")` and `s.Job(jobs.SendWeeklyDigest{}).WeeklyOn(time.Monday, "08:00")` with `OnQueue`/`OnConnection` — [Scheduling: Defining schedules](https://laravel.com/go/docs/scheduling#defining-schedules); [Scheduling queued jobs](https://laravel.com/go/docs/scheduling#scheduling-queued-jobs).
- "A scheduled function runs inside the `schedule:run` process, so a deploy or a crash can stop the function partway through. For work that takes more than a few seconds, schedule a queued job" — [Scheduling queued jobs](https://laravel.com/go/docs/scheduling#scheduling-queued-jobs).
- Running: cron `* * * * * cd /path && ./app schedule:run`. It "waits for all of them to finish before it exits" and "doesn't catch up on minutes it missed" — [Running the scheduler](https://laravel.com/go/docs/scheduling#running-the-scheduler).
- Packages: `app.Schedule(func(ctx context.Context, s *schedule.Schedule) { s.Command("reports:generate").DailyAt("06:00") })`, "and Laravel defines them before the application's own schedule". For a scheduled job, also call `app.Jobs(SendDailyQuote{})`, otherwise "dispatching the job returns an error" — [Scheduling from packages](https://laravel.com/go/docs/scheduling#scheduling-from-packages); [Packages: Commands and scheduled tasks](https://laravel.com/go/docs/packages#commands).
- Multi-server: `.OnOneRunner()` takes a per-minute cache lock (needs a shared cache store). Combine it with `WithoutOverlapping` for long tasks — [Running on one runner](https://laravel.com/go/docs/scheduling#running-on-one-runner).
- Sub-minute tasks (`EveryTenSeconds()`) keep `schedule:run` alive for the rest of the minute. "For work that repeats inside each server process (like flushing counts buffered in memory), use a tick instead." — [Sub-minute tasks](https://laravel.com/go/docs/scheduling#sub-minute-tasks).
- Package commands: a type with `Name()`, `Description()` and `Run(ctx context.Context, c *console.Console) error`, registered with `app.Commands(&Cmd{})`. Names should be prefixed with the package name. An app command with the same name replaces the package's — [Packages: Commands](https://laravel.com/go/docs/packages#commands).
- Long-running commands: "By default, Laravel runs each command inside a trace span for its whole lifetime… Add a `LongRunning` method that returns `true`, and the command runs without the span". `WithTicks() bool` enables ticks in that command, and `RunOnShutdown` ticks run when it exits — [Console: Long-running commands](https://laravel.com/go/docs/console#long-running-commands).
- Signals: commands can trap `os.Interrupt`, and on Unix also `syscall.SIGTERM`, `SIGHUP`, `SIGQUIT`, `SIGUSR1`, `SIGUSR2` — [Console: Handling signals](https://laravel.com/go/docs/console#handling-signals).
- Console background: `laravel.Background(ctx, fn)`. "When the command returns, Laravel waits for the background work to finish before the process exits." — [Console: Background work](https://laravel.com/go/docs/console#background-work).
- The `process` package (Processes) runs external programs (`ffmpeg`, `git`) with timeouts and fakes (`processtest.New`). It is not a worker-supervision facility — [Processes](https://laravel.com/go/docs/processes#introduction).

### Inferences
- Retention: `app.Schedule(func(ctx, s) { s.Call("llmtrace:prune", prune).Daily().OnOneRunner() })`, where `prune` deletes rows older than N days in chunks. Alternatively `s.Job(PruneSpans{}).Daily()` plus `app.Jobs(PruneSpans{})` for long deletes.
- llmtrace's "CLI prints and applies DDL" maps to package commands such as `llmtrace:schema` (print the SQL for the current dialect) and the standard `migrate` for applying it. Package migrations are compiled into the app binary.

### Gaps
- Exact `schedule.Schedule` frequency method list and `WithoutOverlapping` lock semantics were not extracted in full.

## 9. Deployment and Laravel Cloud: binary/process model, scale-to-zero, shutdown and flush, managed data stores

### Takeaway
An app is a single compiled binary (`go build -o app .`) with migrations, seeders and views embedded. Production runs separate processes: `./app` (server), `./app queue:work` (workers) and `./app schedule:run` (cron) or Cloud's scheduler. On SIGTERM the server drains for up to `SERVER_SHUTDOWN_TIMEOUT` (default 20 s), then runs `RunOnShutdown` ticks. Cloud sends SIGTERM and waits a graceful-shutdown timeout (30 s by default per Cloud docs) before killing. Scale-to-zero stops the App cluster after an idle sleep timeout. Cloud offers managed Serverless Postgres, Laravel MySQL and Valkey, and each can itself scale to zero.

### Cited Findings
- "Your application compiles to a single binary, with your migrations, seeders, and views built in": `npm run build` then `go build -o app .` (`GOOS`/`GOARCH` for cross-builds). `public/` and `storage/` sit beside it — [Deployment: Building for production](https://laravel.com/go/docs/deployment#building-for-production).
- `./app` serves on `127.0.0.1:8000` by default (`SERVER_HOST`, `SERVER_PORT`). Run it under a process manager — [Running the server](https://laravel.com/go/docs/deployment#running-the-server).
- Stopping gracefully: "When your process manager stops the old server with `SIGTERM`… Laravel stops accepting new connections and gives the requests in progress time to finish. The server waits up to 20 seconds. To change that limit, set `SERVER_SHUTDOWN_TIMEOUT` to a number of seconds a little below the time your process manager waits before it kills the process… If a request is still running when the limit runs out, Laravel cancels the request's context and answers with a `503`." "Your ticks stop starting new runs, and any tick marked `RunOnShutdown` runs one last time after the requests and background work in progress finish." — [Stopping gracefully](https://laravel.com/go/docs/deployment#stopping-gracefully).
- `/up` health route. `SERVER_MAX_CONNECTIONS` defaults to 8,192 — [Health checks](https://laravel.com/go/docs/deployment#health-checks); [Limiting connections](https://laravel.com/go/docs/deployment#limiting-connections).
- Workers and scheduler: "run at least one queue worker under your process manager, next to the server: `./app queue:work`". Run `./app queue:restart` after replacing the binary, and use a cron entry for `./app schedule:run` — [Queue workers and the scheduler](https://laravel.com/go/docs/deployment#queue-workers-and-the-scheduler).
- systemd example for a worker: `KillSignal=SIGTERM`, `TimeoutStopSec=150`. "Set your supervisor's stop timeout to more than twice your longest job's `Timeout`" — [Running workers in production](https://laravel.com/go/docs/queues#running-workers-in-production).
- Laravel Cloud features listed in the Go docs: autoscaling, scale-to-zero, preview environments, managed MySQL and Postgres, Valkey caches, managed queues, a built-in scheduler ("waking your application on time even when it has scaled to zero"), object storage, WebSockets, logs and metrics. Laravel Go on Cloud auto-binds the port and trusts proxies. Use `QUEUE_CONNECTION=cloud`. With several instances, use `OnOneRunner` and a shared `CACHE_STORE` — [Deploying to Laravel Cloud](https://laravel.com/go/docs/deployment#deploying-to-laravel-cloud).
- Cloud Laravel Go guide: detection via `go.mod` requiring `go.laravel.com`. Build: `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o app .`. Start command `./app`. "When Cloud stops an instance, the server stops accepting new connections and waits up to 20 seconds for running requests to finish. To change that wait, set the `SERVER_SHUTDOWN_TIMEOUT` environment variable." Attaching a DB sets `DATABASE_URL` (new apps register the Postgres driver; switch to `mysql.Driver` for Laravel MySQL). Attaching a cache sets `REDIS_URL` and `CACHE_STORE=redis`. Without a cache, values live in each instance's memory. Cloud runs `./app schedule:work` for the scheduler. Logs go via `LOG_CHANNEL=laravel-cloud-socket`. "Issues doesn't capture errors from Laravel Go applications yet." — [Cloud: Laravel Go deploy guide](https://laravel.com/cloud/docs/deploy-guides/laravel-go).
- Discrepancy: the Laravel Go deployment doc says Cloud "runs `schedule:run` every minute", while the Cloud guide says Cloud runs `./app schedule:work` — [Go deployment](https://laravel.com/go/docs/deployment#deploying-to-laravel-cloud) vs [Cloud Laravel Go guide](https://laravel.com/cloud/docs/deploy-guides/laravel-go).
- Cloud shutdown: "When an instance stops, Cloud sends a `SIGTERM` signal to its processes and waits for your environment's graceful shutdown timeout (30 seconds by default). Then Cloud stops any process that is still running." This applies to deployments, scaling and platform maintenance — [Cloud: Scheduled tasks, Timeouts and interruptions](https://laravel.com/cloud/docs/scheduled-tasks). Deployments: Cloud "gracefully terminates the existing deployment and lets any running processes complete" — [Cloud: Deployments](https://laravel.com/cloud/docs/deployments).
- Scale-to-zero: the App cluster sleeps when no inbound request hits port 8080 within the sleep timeout. New Flex sizes wake in under 500 ms (legacy Flex 5–20 s). Only Flex sizes can scale to zero. "Queued jobs do not wake a sleeping environment". "If a queued job is still running when the sleep timeout elapses, the App cluster will stop and the job may be interrupted." Worker clusters can stay awake or follow the App cluster. A manual wake interval is available — [Cloud: Compute, Scale to zero](https://laravel.com/cloud/docs/compute).
- Autoscaling: HTTP-traffic autoscaling uses in-flight requests. Laravel Go capacity is 348 requests per vCPU, using every vCPU on the instance — [Cloud: Compute, Event loop runtimes](https://laravel.com/cloud/docs/compute).
- Managed queues are "available for Laravel Rust, Laravel Go, Laravel PHP, Symfony, and Rails"; attaching one sets `QUEUE_CONNECTION=cloud`. The graceful shutdown timeout can be overridden only with an entitlement, and "Flex queues cannot extend the graceful shutdown timeout beyond 90 seconds" — [Cloud: Queues](https://laravel.com/cloud/docs/queues).
- Serverless Postgres: autoscaling compute, pgvector, a pgbouncer pooler at a `-pooler` host (up to 10,000 connections), and scale to zero after 60 s to 7 days without queries. It wakes "within a few hundred milliseconds", and "Any open connection keeps the cluster awake, including connections held by queue workers, scheduled tasks, or monitoring tools." — [Cloud: Postgres](https://laravel.com/cloud/docs/resources/databases/postgres).
- Laravel MySQL: Flex sizes scale to zero after an idle timeout of 1 minute to 1 hour. A proxy holds the first connection while compute resumes, adding a few hundred ms — [Cloud: Laravel MySQL](https://laravel.com/cloud/docs/resources/databases/laravel-mysql).
- Laravel Valkey: Redis-compatible, Flex sizes scale to zero with a snapshot and restore, configurable eviction policy, up to 10,000 connections — [Cloud: Valkey](https://laravel.com/cloud/docs/resources/caches/valkey).
- The launch post confirms you can "deploy your compiled binary on your own servers or push straight to Laravel Cloud" — [Laravel blog](https://laravel.com/blog/introducing-laravel-for-go).

### Inferences
- On a scale-to-zero stop or a redeploy, the sequence is: SIGTERM, then the server drains requests and background work (≤ `SERVER_SHUTDOWN_TIMEOUT`, 20 s), then `RunOnShutdown` ticks run, then Cloud kills after its graceful timeout (30 s default). An llmtrace flush tick therefore gets about 10 s of headroom by default. Its final flush should be bounded (e.g. `task.Timeout`), and `SERVER_SHUTDOWN_TIMEOUT` may need lowering. If the spans DB is a sleeping Serverless Postgres or MySQL, the final flush pays a few hundred ms of wake-up.
- Queue workers run as separate processes with their own buffers and ticks. Each process needs its own flush. Ticks already run in `queue:work`, so the same tick covers workers.
- Pooled `*sql.DB` connections held idle by an exporter in an always-on worker could keep a Serverless Postgres cluster awake. This is based only on Cloud's "any open connection keeps the cluster awake" statement.

### Gaps
- The Cloud docs reviewed do not state whether App-cluster sleep (scale-to-zero) sends SIGTERM with the same graceful timeout. The scheduled-tasks page covers "deployments, scaling, and platform maintenance".
- No documented setting found for changing the environment's 30 s graceful shutdown timeout for web instances. Only managed-queue overrides are documented.
- The pgbouncer pooler mode (transaction or session) and its compatibility with prepared statements through Laravel Go's postgres driver are not documented.
- The Cloud Go deploy guide's example (`go 1.26`) is for generic Go apps. Laravel Go requires 1.27.

## 10. Testing: database helpers and fakes usable by a package's tests

### Takeaway
Package tests build an app with `laraveltest.New(t, laravel.Options{Packages: ...}, opts...)`. Options include `laraveltest.RefreshDatabase`, which builds package migrations into a per-package test DB and wraps each test in a rolled-back transaction, and `laraveltest.Env` (e.g. `sqlite::memory:`). Database assertions (`AssertDatabaseHas`/`Count`/`Missing`/`Empty`, `OnConnection`), `client.Tick(name)`, `client.Context()`, time travel and fakes (`httpclienttest`, `queuetest`, `eventtest`, `processtest`, `feature.Fake`, `laraveltest.Lottery`) cover the exporter's behavior without a network.

### Cited Findings
- Package test helper pattern:
  ```go
  with = append([]laraveltest.Option{
      laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}),
      laraveltest.RefreshDatabase,
  }, with...)
  return laraveltest.New(t, laravel.Options{Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{inspire.New()}}, with...)
  ```
  "Each call to `newApp` builds a fresh application with its own sessions, cache, fakes, clock, and configuration, so tests… may run in parallel." `laraveltest.OptionFunc` adjusts `laravel.Options`. Calling `laravel.New` directly lets you test startup failures — [Packages: Testing packages](https://laravel.com/go/docs/packages#testing-packages).
- `RefreshDatabase`: each test package borrows a numbered copy (`laravel_test_1`…) on PG/MySQL (the DB user needs CREATE DATABASE). On SQLite, "each client gets a new database in memory". Copies are rebuilt when code or migrations change. "Each client runs in a transaction that's never committed… your application's own transactions run as savepoints inside it." Caveats: auto-increment IDs keep counting, and "Rows that a test writes aren't visible to other connections" — [Testing: Refreshing the database](https://laravel.com/go/docs/testing#refreshing-the-database).
- Tests ignore `DB_CONNECTION`. To test other engines, run with e.g. `DATABASE_URL=mysql://root@127.0.0.1/laravel go test ./...` — [Database: Configuration note](https://laravel.com/go/docs/database#defining-more-connections).
- Assertions: `AssertDatabaseHas(table, values)`, `AssertDatabaseMissing`, `AssertDatabaseCount`, `AssertDatabaseEmpty`, `AssertModelExists`, `AssertModelMissing`, and `client.OnConnection("reporting").AssertDatabaseCount(...)` — [Database assertions](https://laravel.com/go/docs/testing#database-assertions).
- Seeding: `client.Create(factory)`, `client.Seed("name")`, `laraveltest.SeedOnce(...)`. Packages register seeders with `app.Seeders(laravel.Seeder{Name: "billing:plans", Run: seedPlans})` — [Seeding the database](https://laravel.com/go/docs/testing#seeding-the-database); [Packages: Seeders](https://laravel.com/go/docs/packages#seeders).
- Fakes list: `broadcasttest`, `eventtest`, `httpclienttest`, `mailtest`, `notificationtest`, `processtest`, `queuetest`, `slacktest`, `smstest`, plus `laraveltest.FakeDisk` and `feature.Fake`. "An application holds one fake of each kind" — [Testing: Fakes](https://laravel.com/go/docs/testing#fakes).
- HTTP fakes: `httpclienttest.New(client).Respond("api.openai.com/*", httpclienttest.Text("data: ...\n\n").WithHeader("Content-Type", "text/event-stream"))`, plus `JSON`, `Status`, `FailedConnection()`, `NewSequence(...).WhenEmpty(...)`, `AnswerFunc`, `AssertSent(func(*httpclienttest.Request) bool)`, `AssertSentCount`, `AssertNothingSent`. Faked requests go through client hooks and retries — [HTTP Client: Testing](https://laravel.com/go/docs/http-client#testing).
- Queue fake: `queued := queuetest.New(client)`, `queued.AssertPushed[jobs.X]()`, `AssertPushedTimes[...]`, `AssertPushed(func(job queuetest.Job[T]) bool)` — [Faking the queue](https://laravel.com/go/docs/queues#faking-the-queue).
- Ticks in tests: `client.Tick("name")` — [Testing ticks](https://laravel.com/go/docs/tasks#testing-ticks). Time travel: `client.Travel(25 * time.Hour)` — [Time travel](https://laravel.com/go/docs/testing#time-travel). Lottery control: `laraveltest.Lottery(lottery.AlwaysWin)` — [Lottery: Testing](https://laravel.com/go/docs/lottery#testing).
- Background work in tests: "a request returns only once the background work it started has finished" — [Context: Background work](https://laravel.com/go/docs/context#background-work).

### Inferences
- An exporter test could: create the client with `RefreshDatabase`, make a request that records spans, call `client.Tick("llmtrace-flush")`, then `AssertDatabaseCount("llm_spans", n)`. Flushing the same batch twice and asserting the count is unchanged tests idempotency.
- Because test rows are invisible to other connections, an exporter using a separate `db.Open` pool would not see or write into the test transaction. Tests would need the exporter to use the context's connection, or `OnConnection` with a named connection.
- Vendor SDK calls (own `http.Client`) need the "replacing dependencies" approach (a local test server) rather than `httpclienttest`.

### Gaps
- I did not extract the full "Replacing dependencies" section of the testing guide (pointing third-party SDKs at a test server).
