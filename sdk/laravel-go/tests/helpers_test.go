package tests

import (
	"context"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	"go.mongodb.org/mongo-driver/v2/bson"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/export"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/hook"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

// newTracer is [llmtrace.New] with a store that isn't MongoDB.
func newTracer(store export.Store, configure ...func(*llmtrace.Config)) *llmtrace.Tracer {
	return hook.NewWithStore.(func(export.Store, ...func(*llmtrace.Config)) *llmtrace.Tracer)(store, configure...)
}

// newApp starts a Laravel application with llmtrace installed, writing to the
// returned store instead of MongoDB.
func newApp(t *testing.T, change ...func(*llmtrace.Config)) (*laraveltest.Client, *spantest.Store) {
	t.Helper()
	store := &spantest.Store{}
	return newAppWith(t, store, laravel.Options{}, change...), store
}

func newAppWith(t *testing.T, store export.Store, options laravel.Options, change ...func(*llmtrace.Config)) *laraveltest.Client {
	t.Helper()
	tracer := newTracer(store, append([]func(*llmtrace.Config){func(cfg *llmtrace.Config) {
		cfg.Project, cfg.Prices = "test", spantest.Prices()
	}}, change...)...)
	options.Packages = append(options.Packages, tracer)
	return laraveltest.New(t, options, laraveltest.Env(map[string]string{
		"LLMTRACE_MONGO_URL": "mongodb://unused", "DATABASE_URL": databaseURL(options)}))
}

func databaseURL(options laravel.Options) string {
	if len(options.Drivers) > 0 {
		return "sqlite::memory:"
	}
	return ""
}

// spans flushes, and returns the stored documents by span name.
func spans(t *testing.T, ctx context.Context, store *spantest.Store) map[string]bson.D {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := llmtrace.From(ctx).Flush(ctx); err != nil {
		t.Fatal(err)
	}
	byName := map[string]bson.D{}
	for _, doc := range store.Written() {
		doc := doc.(bson.D)
		name := spantest.Field(t, doc, "name").(string)
		if _, duplicate := byName[name]; duplicate {
			t.Errorf("there is more than one span named %q", name)
		}
		byName[name] = doc
	}
	return byName
}
