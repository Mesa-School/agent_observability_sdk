package tests

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/routing"
	"go.laravel.com/web"
	"go.mongodb.org/mongo-driver/v2/bson"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

type LookupError struct{ id int }

func (e *LookupError) Error() string { return fmt.Sprintf("no account %d", e.id) }

func TestASpanIsRecorded(t *testing.T) {
	client, store := newApp(t)
	_, span := llmtrace.Start(client.Context(), "search", llmtrace.TypeTool)
	span.SetAttribute("index", "faq")
	span.SetOutput(map[string]any{"docs": 3})
	span.End(nil)

	doc := spans(t, client.Context(), store)["search"]
	spantest.AssertField(t, doc, "project_id", "test")
	spantest.AssertField(t, doc, "type", "tool")
	spantest.AssertField(t, doc, "status", "ok")
	// What you record yourself is stored even though content capture is off.
	spantest.AssertField(t, doc, "output", bson.D{{Key: "docs", Value: int64(3)}})
	spantest.AssertField(t, spantest.Field(t, doc, "attributes").(bson.D), "index", "faq")
	if start, end := spantest.Field(t, doc, "start_time").(time.Time), spantest.Field(t, doc, "end_time").(time.Time); end.Before(start) {
		t.Errorf("the span ended %s before it started", start.Sub(end))
	}
}

func TestNestedSpansShareTheTraceAndLinkToTheirParent(t *testing.T) {
	client, store := newApp(t)
	ctx, root := llmtrace.Start(client.Context(), "root", llmtrace.TypeAgent)
	childCtx, child := llmtrace.Start(ctx, "child", llmtrace.TypeTool)
	_, grandchild := llmtrace.Start(childCtx, "grandchild", llmtrace.TypeTool)
	grandchild.End(nil)
	child.End(nil)
	_, sibling := llmtrace.Start(ctx, "sibling", llmtrace.TypeTool)
	sibling.End(nil)
	root.End(nil)

	by := spans(t, client.Context(), store)
	spantest.AssertNoField(t, by["root"], "parent_span_id")
	spantest.AssertField(t, by["root"], "trace_id", spantest.Field(t, by["root"], "_id"))
	for name, parent := range map[string]string{"child": "root", "grandchild": "child", "sibling": "root"} {
		spantest.AssertField(t, by[name], "trace_id", root.TraceID())
		spantest.AssertField(t, by[name], "parent_span_id", spantest.Field(t, by[parent], "_id"))
	}
	if root.SpanID() != root.TraceID() || child.TraceID() != root.TraceID() {
		t.Error("the spans' ids don't link to the trace")
	}
}

func TestGoroutinesAttachToTheSpanTheyWereStartedIn(t *testing.T) {
	client, store := newApp(t)
	ctx, root := llmtrace.Start(client.Context(), "root", llmtrace.TypeAgent)
	var wg sync.WaitGroup
	for _, name := range []string{"a", "b"} {
		wg.Go(func() {
			_, span := llmtrace.Start(ctx, name, llmtrace.TypeTool)
			span.End(nil)
		})
	}
	wg.Wait()
	root.End(nil)
	by := spans(t, client.Context(), store)
	for _, name := range []string{"a", "b"} {
		spantest.AssertField(t, by[name], "parent_span_id", root.SpanID())
	}
}

func TestTraceReturnsTheResultAndMarksErrors(t *testing.T) {
	client, store := newApp(t)
	got, err := llmtrace.Trace(client.Context(), "works", llmtrace.TypeTool, func(context.Context, *llmtrace.Span) (int, error) { return 5, nil })
	if got != 5 || err != nil {
		t.Errorf("Trace returned %v, %v", got, err)
	}
	failure := &LookupError{7}
	if _, err := llmtrace.Trace(client.Context(), "fails", llmtrace.TypeTool, func(context.Context, *llmtrace.Span) (int, error) {
		return 0, failure
	}); err != failure {
		t.Errorf("Trace changed the error to %v", err)
	}
	by := spans(t, client.Context(), store)
	spantest.AssertNoField(t, by["works"], "output", "error") // results are content
	spantest.AssertField(t, by["fails"], "status", "error")
	spantest.AssertField(t, by["fails"], "error", "LookupError") // and so are messages
}

func TestTraceStoresTheResultWhenContentIsCaptured(t *testing.T) {
	client, store := newApp(t, func(c *llmtrace.Config) { c.CaptureContent = true })
	llmtrace.Trace(client.Context(), "returned", llmtrace.TypeTool, func(context.Context, *llmtrace.Span) (string, error) { return "hi", nil })
	llmtrace.Trace(client.Context(), "explicit", llmtrace.TypeTool, func(_ context.Context, s *llmtrace.Span) (string, error) {
		s.SetOutput("chosen")
		return "hi", nil
	})
	by := spans(t, client.Context(), store)
	spantest.AssertField(t, by["returned"], "output", "hi")
	spantest.AssertField(t, by["explicit"], "output", "chosen")
}

func TestAPanicIsRecordedAndContinues(t *testing.T) {
	client, store := newApp(t)
	func() {
		defer func() {
			if p := recover(); p != "boom" {
				t.Errorf("recovered %v, want the original panic", p)
			}
		}()
		llmtrace.Trace(client.Context(), "panics", llmtrace.TypeTool, func(context.Context, *llmtrace.Span) (int, error) { panic("boom") })
	}()
	doc := spans(t, client.Context(), store)["panics"]
	spantest.AssertField(t, doc, "status", "error")
	spantest.AssertField(t, doc, "error", "panic")
}

func TestDetailsAreCopiedOntoEverySpanStartedWithTheContext(t *testing.T) {
	client, store := newApp(t)
	base := llmtrace.With(client.Context(), llmtrace.Details{UserID: "u1", SessionID: "s1", Tags: []string{"prod"},
		Metadata: map[string]any{"plan": "pro", "seats": 3}})
	nested := llmtrace.With(base, llmtrace.Details{UserID: "u2", Tags: []string{"prod", "beta"}, Metadata: map[string]any{"plan": "free"}})
	for name, ctx := range map[string]context.Context{"base": base, "nested": nested, "outside": client.Context()} {
		_, span := llmtrace.Start(ctx, name, llmtrace.TypeSpan)
		span.End(nil)
	}
	by := spans(t, client.Context(), store)
	spantest.AssertField(t, by["base"], "user_id", "u1")
	spantest.AssertField(t, by["base"], "session_id", "s1")
	spantest.AssertField(t, by["base"], "tags", bson.A{"prod"})
	spantest.AssertField(t, spantest.Field(t, by["base"], "attributes").(bson.D), "plan", "pro")

	spantest.AssertField(t, by["nested"], "user_id", "u2")
	spantest.AssertField(t, by["nested"], "session_id", "s1")
	spantest.AssertField(t, by["nested"], "tags", bson.A{"prod", "beta"})
	spantest.AssertField(t, spantest.Field(t, by["nested"], "attributes").(bson.D), "plan", "free")
	spantest.AssertField(t, spantest.Field(t, by["nested"], "attributes").(bson.D), "seats", int64(3))

	spantest.AssertNoField(t, by["outside"], "user_id", "session_id")
}

func TestContextsDerivedFromTheSameOneDoNotShareTags(t *testing.T) {
	client, store := newApp(t)
	// Added one by one, so the slice has room to append in place.
	base := client.Context()
	for _, tag := range []string{"1", "2", "3"} {
		base = llmtrace.With(base, llmtrace.Details{Tags: []string{tag}})
	}
	a, b := llmtrace.With(base, llmtrace.Details{Tags: []string{"a"}}), llmtrace.With(base, llmtrace.Details{Tags: []string{"b"}})
	for name, ctx := range map[string]context.Context{"a": a, "b": b} {
		_, span := llmtrace.Start(ctx, name, llmtrace.TypeSpan)
		span.End(nil)
	}
	by := spans(t, client.Context(), store)
	spantest.AssertField(t, by["a"], "tags", bson.A{"1", "2", "3", "a"})
	spantest.AssertField(t, by["b"], "tags", bson.A{"1", "2", "3", "b"})
}

func TestSpansOfARolledBackTransactionAreKept(t *testing.T) {
	store := &spantest.Store{}
	client := newAppWith(t, store, laravel.Options{Drivers: []db.Driver{sqlite.Driver}})
	err := db.Transaction(client.Context(), func(ctx context.Context) error {
		_, err := llmtrace.Trace(ctx, "charge", llmtrace.TypeTool, func(context.Context, *llmtrace.Span) (int, error) { return 0, spantest.ErrDown })
		return err
	})
	if !errors.Is(err, spantest.ErrDown) {
		t.Fatal(err)
	}
	spantest.AssertField(t, spans(t, client.Context(), store)["charge"], "status", "error")
}

type answerJob struct{ Question string }

func (j answerJob) Handle(ctx context.Context) error {
	_, span := llmtrace.Start(ctx, "in job", llmtrace.TypeTool)
	span.End(nil)
	return nil
}

func TestAQueuedJobContinuesTheTraceThatDispatchedIt(t *testing.T) {
	store := &spantest.Store{}
	client := newAppWith(t, store, laravel.Options{Jobs: []any{answerJob{}}})
	ctx := llmtrace.With(client.Context(), llmtrace.Details{UserID: "u1", Metadata: map[string]any{"plan": "pro"}})
	ctx, root := llmtrace.Start(ctx, "root", llmtrace.TypeAgent)
	if _, err := queue.Dispatch(ctx, answerJob{"hi"}); err != nil {
		t.Fatal(err)
	}
	root.End(nil)
	job := spans(t, client.Context(), store)["in job"]
	spantest.AssertField(t, job, "trace_id", root.TraceID())
	spantest.AssertField(t, job, "parent_span_id", root.SpanID())
	spantest.AssertField(t, job, "user_id", "u1")
	spantest.AssertField(t, spantest.Field(t, job, "attributes").(bson.D), "plan", "pro")
}

func TestARequestIsAContext(t *testing.T) {
	store := &spantest.Store{}
	client := newAppWith(t, store, laravel.Options{Routes: laravel.Routes{
		Web: func(route *routing.Router, _ *config.Config) {
			route.Get("/ask", func(r *web.Request) *web.Response {
				answer, _ := llmtrace.Trace(r, "answer", llmtrace.TypeAgent, func(context.Context, *llmtrace.Span) (string, error) { return "42", nil })
				return web.Text(answer)
			})
		},
	}})
	client.Get("/ask").AssertOK().AssertSee("42")
	spantest.AssertField(t, spans(t, client.Context(), store)["answer"], "type", "agent")
}

type oneOff struct{}

func (oneOff) Name() string        { return "app:one-off" }
func (oneOff) Description() string { return "Records a span and exits" }
func (oneOff) Run(ctx context.Context, _ *console.Console) error {
	_, span := llmtrace.Start(ctx, "from command", llmtrace.TypeSpan)
	span.End(nil)
	return nil
}

func TestSpansOfAOneOffCommandAreWrittenBeforeItExits(t *testing.T) {
	store := &spantest.Store{OnWrite: func(int) error { time.Sleep(50 * time.Millisecond); return nil }}
	client := newAppWith(t, store, laravel.Options{Commands: []laravel.Command{oneOff{}}})
	client.Command("app:one-off").AssertSuccessful()
	if got := store.Written(); len(got) != 1 { // no flush: the process would be gone by now
		t.Errorf("%d spans were written when the command ended, want 1", len(got))
	}
}

func TestAManualLLMSpanIsPriced(t *testing.T) {
	client, store := newApp(t)
	_, span := llmtrace.Start(client.Context(), "generate", llmtrace.TypeLLM)
	span.SetModel("gpt-6.2-sol", "vllm")
	span.SetUsage(llmtrace.Usage{InputTokens: 1_000_000, OutputTokens: 100_000})
	span.MarkFirstToken()
	span.End(nil)
	_, gemini := llmtrace.Start(client.Context(), "gemini", llmtrace.TypeLLM)
	gemini.SetProviderUsage(llmtrace.UsageGemini, map[string]any{"promptTokenCount": 10})
	gemini.End(nil)

	by := spans(t, client.Context(), store)
	spantest.AssertField(t, by["generate"], "provider", "vllm")
	spantest.AssertField(t, by["generate"], "cost_usd", spantest.Decimal128(t, "3"))
	spantest.Field(t, by["generate"], "first_token_at")
	spantest.AssertField(t, by["gemini"], "input_tokens", int64(10))
}

func TestEndingASpanTwiceRecordsItOnce(t *testing.T) {
	client, store := newApp(t)
	_, span := llmtrace.Start(client.Context(), "once", llmtrace.TypeSpan)
	span.End(nil)
	span.End(errors.New("too late"))
	span.SetOutput("too late") // must not race with the exporter either
	doc := spans(t, client.Context(), store)["once"]
	spantest.AssertField(t, doc, "status", "ok")
	spantest.AssertNoField(t, doc, "output")
}

func TestASpanMayBeUsedFromSeveralGoroutines(t *testing.T) {
	client, store := newApp(t)
	_, span := llmtrace.Start(client.Context(), "shared", llmtrace.TypeSpan)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			span.SetAttribute("k", 1)
			span.SetOutput("x")
			span.End(nil)
		})
	}
	wg.Wait()
	spans(t, client.Context(), store)
}

// useEverything calls the whole API, which must do nothing when tracing is off.
func useEverything(t *testing.T, ctx context.Context) {
	t.Helper()
	ctx, span := llmtrace.Start(llmtrace.With(ctx, llmtrace.Details{UserID: "u"}), "x", llmtrace.TypeLLM)
	span.SetInput("x")
	span.SetOutput("x")
	span.SetAttribute("k", "v")
	span.SetModel("m", "p")
	span.SetUsage(llmtrace.Usage{})
	span.SetProviderUsage(llmtrace.UsageGemini, nil)
	span.MarkFirstToken()
	span.End(errors.New("x"))
	if span.TraceID() != "" || span.SpanID() != "" {
		t.Error("a span has ids while tracing is off")
	}
	if got, err := llmtrace.Trace(ctx, "x", llmtrace.TypeTool, func(context.Context, *llmtrace.Span) (int, error) { return 1, nil }); got != 1 || err != nil {
		t.Errorf("Trace returned %v, %v", got, err)
	}
}

func TestTracingIsOffWithoutAMongoURL(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{llmtrace.New()}},
		laraveltest.Env(map[string]string{"LLMTRACE_MONGO_URL": ""}))
	useEverything(t, client.Context())
	if err := llmtrace.From(client.Context()).Flush(client.Context()); err != nil {
		t.Error(err)
	}
	if s := llmtrace.From(client.Context()).Stats(); s != (llmtrace.Stats{}) {
		t.Errorf("stats = %+v", s)
	}
}

func TestTracingIsOffOutsideAnApplicationThatInstalledThePackage(t *testing.T) {
	useEverything(t, t.Context())
	useEverything(t, laraveltest.New(t, laravel.Options{}).Context())
}

func TestTheShutdownTickWritesWhatIsPending(t *testing.T) {
	client, store := newApp(t)
	_, span := llmtrace.Start(client.Context(), "pending", llmtrace.TypeSpan)
	span.End(nil)
	if err := client.Tick("llmtrace:flush"); err != nil {
		t.Fatal(err)
	}
	if len(store.Written()) != 1 {
		t.Error("the tick didn't write the span")
	}
}

func TestTheFlushTickRunsAtShutdown(t *testing.T) {
	app, err := laravel.New(laravel.Options{Config: laraveltest.Config(), Env: config.NewEnv(nil), Packages: []laravel.Package{llmtrace.New()}})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	for _, tick := range app.Ticks() {
		if tick.Name == "llmtrace:flush" && tick.RunOnShutdown {
			return
		}
	}
	t.Error("nothing writes the last spans when a server stops")
}

func TestClosingStopsTracing(t *testing.T) {
	client, store := newApp(t)
	_, before := llmtrace.Start(client.Context(), "before", llmtrace.TypeSpan)
	before.End(nil)
	if err := llmtrace.From(client.Context()).Close(client.Context()); err != nil {
		t.Fatal(err)
	}
	_, after := llmtrace.Start(client.Context(), "after", llmtrace.TypeSpan)
	after.End(nil)
	if by := spans(t, client.Context(), store); len(by) != 1 {
		t.Errorf("spans = %v", by)
	}
	if s := llmtrace.From(client.Context()).Stats(); s.DroppedClosed != 1 {
		t.Errorf("stats = %+v", s)
	}
}

func register(t *testing.T, env map[string]string, change ...func(*llmtrace.Config)) (*llmtrace.Config, error) {
	t.Helper()
	var cfg *llmtrace.Config
	_, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(env),
		Packages: []laravel.Package{llmtrace.New(append(change, func(c *llmtrace.Config) { cfg = c })...)},
	})
	return cfg, err
}

func TestSettingsComeFromTheEnvironment(t *testing.T) {
	cfg, err := register(t, map[string]string{"APP_ENV": "staging"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database != "llmtrace" || cfg.Collection != "llm_spans" || cfg.Project != "default" || cfg.CaptureContent ||
		cfg.MaxFieldChars != 20_000 || cfg.BatchSize != 256 || cfg.FlushInterval != time.Second ||
		cfg.MaxQueue != 10_000 || cfg.MaxRetries != 3 || cfg.Environment != "staging" || cfg.Prices == nil {
		t.Errorf("defaults = %+v", cfg)
	}
	file := filepath.Join(t.TempDir(), "prices.json")
	if err := os.WriteFile(file, []byte(`{"version": "mine", "models": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = register(t, map[string]string{"LLMTRACE_MONGO_URL": "mongodb://db", "LLMTRACE_DATABASE": "d",
		"LLMTRACE_COLLECTION": "c", "LLMTRACE_PROJECT": "p", "LLMTRACE_CAPTURE_CONTENT": "true",
		"LLMTRACE_ENVIRONMENT": "e", "LLMTRACE_RELEASE": "r", "LLMTRACE_MAX_FIELD_CHARS": "10",
		"LLMTRACE_PRICES_FILE": file}, func(c *llmtrace.Config) { c.Project = "from code" })
	if err != nil {
		t.Fatal(err)
	}
	got := []any{cfg.MongoURL, cfg.Database, cfg.Collection, cfg.Project, cfg.CaptureContent, cfg.Environment,
		cfg.Release, cfg.MaxFieldChars, cfg.Prices.Version}
	if want := []any{"mongodb://db", "d", "c", "from code", true, "e", "r", 10, "mine"}; !reflect.DeepEqual(got, want) {
		t.Errorf("settings = %v, want %v", got, want)
	}
}

func TestInvalidSettingsStopTheApplicationFromStarting(t *testing.T) {
	for setting, value := range map[string]string{
		"LLMTRACE_MONGO_URL":       "postgres://user:hunter2@db",
		"LLMTRACE_PRICES_FILE":     "missing.json",
		"LLMTRACE_CAPTURE_CONTENT": "maybe",
		"LLMTRACE_MAX_FIELD_CHARS": "0",
	} {
		_, err := register(t, map[string]string{setting: value})
		if err == nil {
			t.Errorf("%s=%s was accepted", setting, value)
		} else if !strings.Contains(err.Error(), "LLMTRACE_") || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s=%s: the error should name the setting and not the password: %v", setting, value, err)
		}
	}
}
