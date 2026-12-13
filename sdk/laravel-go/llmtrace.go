// Package llmtrace records the LLM calls and agent steps of a Laravel Go
// application in your own MongoDB, with their tokens, cost, timing and errors.
//
// List the package in bootstrap/app.go and set LLMTRACE_MONGO_URL:
//
//	Packages: []laravel.Package{llmtrace.New()},
//
// Give its middleware to the OpenAI or Anthropic client, and pass the request
// (or a job's or command's context) to each call:
//
//	client := openai.NewClient(option.WithMiddleware(llmtrace.Middleware))
//	completion, err := client.Chat.Completions.New(r, params)
//
// Group the steps of an agent with [Trace] or [Start], and say whom they were
// for with [With].
//
// Tracing never blocks or fails your code: spans are queued in memory and
// written in the background, and are dropped and counted if MongoDB is down.
package llmtrace

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/export"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/hook"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/mongostore"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/record"
)

// flushTimeout is how long the final write may hold up the process's shutdown.
const flushTimeout = 5 * time.Second

// Tracer is the llmtrace package. Create it with [New].
type Tracer struct {
	configure []func(cfg *Config)
	openStore func(cfg *Config) export.Store

	// active is nil while tracing is off.
	active atomic.Pointer[active]
}

// active is what one [Tracer.Register] set up.
type active struct {
	cfg *Config
	*export.Exporter
}

// New returns the package to list in Options.Packages. Each configure function
// may change the settings read from the environment:
//
//	llmtrace.New(func(cfg *llmtrace.Config) { cfg.Mask = redactEmails })
func New(configure ...func(cfg *Config)) *Tracer {
	return &Tracer{configure: configure, openStore: func(cfg *Config) export.Store {
		return mongostore.New(cfg.MongoURL, cfg.Database, cfg.Collection)
	}}
}

func init() {
	hook.NewWithStore = func(store export.Store, configure ...func(cfg *Config)) *Tracer {
		return &Tracer{configure: configure, openStore: func(*Config) export.Store { return store }}
	}
}

// From returns the Tracer installed on ctx's application. It panics when the
// application didn't install the package.
func From(ctx context.Context) *Tracer { return laravel.ServicesOf[*Tracer](ctx) }

// Register implements [laravel.Package].
func (t *Tracer) Register(app *laravel.Registrar) error {
	env := app.Env()
	cfg := &Config{
		MongoURL:        env.String("LLMTRACE_MONGO_URL", ""),
		Database:        env.String("LLMTRACE_DATABASE", "llmtrace"),
		Collection:      env.String("LLMTRACE_COLLECTION", "llm_spans"),
		Project:         env.String("LLMTRACE_PROJECT", "default"),
		CaptureContent:  env.Bool("LLMTRACE_CAPTURE_CONTENT", false),
		CollectMetadata: env.Bool("LLMTRACE_COLLECT_METADATA", true),
		FullIP:          env.Bool("LLMTRACE_FULL_IP", false),
		Environment:     env.String("LLMTRACE_ENVIRONMENT", env.String("APP_ENV", "")),
		Release:         env.String("LLMTRACE_RELEASE", ""),
		MaxFieldChars:   env.Int("LLMTRACE_MAX_FIELD_CHARS", 20_000),
		BatchSize:       256,
		FlushInterval:   time.Second,
		MaxQueue:        10_000,
		MaxRetries:      3,
	}
	var err error
	if file := env.String("LLMTRACE_PRICES_FILE", ""); file != "" {
		if cfg.Prices, err = LoadPrices(file); err != nil {
			return fmt.Errorf("LLMTRACE_PRICES_FILE: %w", err)
		}
	}
	for _, configure := range t.configure {
		configure(cfg)
	}
	if cfg.Prices == nil {
		cfg.Prices = DefaultPrices()
	}
	if err := cfg.validate(); err != nil {
		return err
	}

	// Register may run more than once, so it opens no connection and starts no
	// goroutine: both wait for the first span.
	t.active.Store(nil)
	if cfg.MongoURL != "" {
		t.active.Store(&active{cfg, newExporter(t.openStore(cfg), cfg)})
		if cfg.CollectMetadata {
			app.Middleware(func(m *laravel.Middleware) {
				m.Global.Append(collectRequest{cfg.FullIP})
				m.Web.Prepend(collectRoute{})
				m.API.Prepend(collectRoute{})
			})
		}
	}
	app.Services(t)
	app.Commands(&mongostore.MigrateCommand{URL: cfg.MongoURL, Database: cfg.Database, Collection: cfg.Collection})
	app.Ticks(laravel.Tick{
		// The exporter writes on its own. This is for the run at shutdown, which
		// comes after the last request or job has ended its spans.
		Name: "llmtrace:flush", Every: time.Minute, RunOnShutdown: true,
		Run: func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, flushTimeout)
			defer cancel()
			if t.Flush(ctx) != nil {
				slog.WarnContext(ctx, "llmtrace: MongoDB is slow or down", "spans_waiting", t.Stats().Pending)
			}
			return nil
		},
	})
	return nil
}

// newExporter passes each part of cfg to the code that uses it.
func newExporter(store export.Store, cfg *Config) *export.Exporter {
	content := &record.Options{
		Project: cfg.Project, Environment: cfg.Environment, Release: cfg.Release,
		CaptureContent: cfg.CaptureContent, MaxFieldChars: cfg.MaxFieldChars, Mask: cfg.Mask, Prices: cfg.Prices,
	}
	if cfg.CollectMetadata {
		content.Server = thisServer()
	}
	return export.New(store, export.Options{
		BatchSize: cfg.BatchSize, FlushInterval: cfg.FlushInterval, MaxQueue: cfg.MaxQueue, MaxRetries: cfg.MaxRetries,
	}, func(r *record.Record) any { return record.Document(r, content) })
}

func (cfg *Config) validate() error {
	// The rest of the URL is only checked on the first write, because reading a
	// mongodb+srv URL takes a DNS lookup. Don't print it: it holds a password.
	if cfg.MongoURL != "" && !strings.HasPrefix(cfg.MongoURL, "mongodb://") && !strings.HasPrefix(cfg.MongoURL, "mongodb+srv://") {
		return errors.New("LLMTRACE_MONGO_URL must start with mongodb:// or mongodb+srv://")
	}
	for name, n := range map[string]int{"LLMTRACE_MAX_FIELD_CHARS": cfg.MaxFieldChars, "llmtrace: Config.BatchSize": cfg.BatchSize,
		"llmtrace: Config.MaxQueue": cfg.MaxQueue, "llmtrace: Config.FlushInterval": int(cfg.FlushInterval)} {
		if n <= 0 {
			return fmt.Errorf("%s must be more than 0", name)
		}
	}
	return nil
}

// Flush waits until the spans recorded so far are written or given up on, or
// ctx ends. You rarely need it: servers and workers write what is left when
// they stop, and commands before they exit.
func (t *Tracer) Flush(ctx context.Context) error {
	if a := t.active.Load(); a != nil {
		return a.Flush(ctx)
	}
	return nil
}

// Close flushes and disconnects from MongoDB. Later spans are dropped. An
// application doesn't need it, but a test may.
func (t *Tracer) Close(ctx context.Context) error {
	if a := t.active.Load(); a != nil {
		return a.Close(ctx)
	}
	return nil
}

// Stats counts what happened to the spans of this process: how many were
// Emitted, Exported or are still Pending, and how many were dropped because the
// queue was full, MongoDB kept failing or the tracer was closed.
type Stats = export.Stats

// Stats returns the counts so far.
func (t *Tracer) Stats() Stats {
	if a := t.active.Load(); a != nil {
		return a.Stats()
	}
	return Stats{}
}

var warnNotInstalled sync.Once

// tracing returns what records ctx's spans, or nil when tracing is off.
func tracing(ctx context.Context) (a *active) {
	defer func() {
		if recover() != nil { // ServicesOf panics for a context without the package
			a = nil
			warnNotInstalled.Do(func() {
				slog.Warn("llmtrace: a span was not recorded, because its context doesn't come from an application that lists " +
					"llmtrace.New() in Options.Packages: pass the request, or the ctx of a job or command, instead of context.Background()")
			})
		}
	}()
	return From(ctx).active.Load()
}

// startWorker returns what runs the exporter's worker for a span of ctx.
func (a *active) startWorker(ctx context.Context) func(work func(context.Context, time.Duration)) {
	return func(work func(context.Context, time.Duration)) {
		if _, ok := laravel.CurrentHost(ctx); ok {
			// A server or worker: the shutdown tick writes what is left.
			go work(context.Background(), a.cfg.FlushInterval)
			return
		}
		// A one-off command or a test has no ticks, but waits for background
		// work before it ends. Outside keeps a transaction from delaying this.
		laravel.Background(db.Outside(ctx), func(ctx context.Context) error {
			work(ctx, 0)
			return nil
		})
	}
}
