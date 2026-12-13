package llmtrace

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/jsonvalue"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/record"
)

// The usual types of span. A type is stored as is, so you may use others.
const (
	TypeSpan      = "span"
	TypeAgent     = "agent"
	TypeLLM       = record.TypeLLM
	TypeTool      = "tool"
	TypeRetriever = "retriever"
)

// A Span is one timed step of a trace. Its methods may be called from several
// goroutines, and do nothing after End. They also do nothing on a nil Span,
// which is what you get while tracing is off, so you never have to check.
type Span struct {
	active *active
	ctx    context.Context

	mu    sync.Mutex
	ended bool
	rec   record.Record
}

// Start begins a span of the given type. Spans started with the returned
// context become its children. End the span exactly where the work ends:
//
//	ctx, span := llmtrace.Start(r, "answer", llmtrace.TypeAgent)
//	defer func() { span.End(err) }()
//
// [Trace] does this for you.
func Start(ctx context.Context, name, spanType string) (context.Context, *Span) {
	s := newSpan(ctx, name, spanType)
	if s == nil {
		return ctx, nil
	}
	child := s.rec.Scope
	child.TraceID, child.ParentID = s.rec.TraceID, s.rec.SpanID
	return withScope(ctx, child), s
}

// newSpan begins a span that nothing can be a child of.
func newSpan(ctx context.Context, name, spanType string) *Span {
	a := tracing(ctx)
	if a == nil {
		return nil
	}
	scope := scopeOf(ctx)
	s := &Span{active: a, ctx: ctx, rec: record.Record{SpanID: record.NewID(), TraceID: scope.TraceID, ParentID: scope.ParentID,
		Name: name, Type: spanType, Status: "ok", Start: time.Now(), Scope: scope}}
	if s.rec.TraceID == "" { // the first span of a trace names it
		s.rec.TraceID = s.rec.SpanID
	}
	return s
}

// Trace runs fn in a span and returns its results unchanged. An error or panic
// marks the span as failed. With content capture on, fn's result is stored as
// the span's output, unless fn sets one itself.
//
//	docs, err := llmtrace.Trace(ctx, "search", llmtrace.TypeTool,
//		func(ctx context.Context, span *llmtrace.Span) ([]Doc, error) {
//			return search(ctx, query)
//		})
func Trace[T any](ctx context.Context, name, spanType string, fn func(ctx context.Context, span *Span) (T, error)) (T, error) {
	ctx, span := Start(ctx, name, spanType)
	finished := false
	defer func() {
		if !finished { // fn panicked: record it, and let the panic go on
			span.fail(&record.Error{Type: "panic"})
		}
	}()
	result, err := fn(ctx, span)
	finished = true
	if err == nil && span != nil && span.active.cfg.CaptureContent {
		span.update(func(r *record.Record) {
			if r.Output == nil {
				r.Output = jsonvalue.Snapshot(result)
			}
		})
	}
	span.End(err)
	return result, err
}

func (s *Span) update(change func(r *record.Record)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		change(&s.rec)
	}
}

// TraceID returns the id shared by every span of the trace, or "" while tracing
// is off.
func (s *Span) TraceID() string {
	if s == nil {
		return ""
	}
	return s.rec.TraceID
}

// SpanID returns the span's id, or "" while tracing is off.
func (s *Span) SpanID() string {
	if s == nil {
		return ""
	}
	return s.rec.SpanID
}

// SetInput records what the step was given. Calling it is a choice to store the
// value, so it is stored even when content capture is off.
func (s *Span) SetInput(v any) {
	if s != nil {
		v = jsonvalue.Snapshot(v)
		s.update(func(r *record.Record) { r.Input = v })
	}
}

// SetOutput records what the step produced. Like with SetInput, it is stored
// even when content capture is off.
func (s *Span) SetOutput(v any) {
	if s != nil {
		v = jsonvalue.Snapshot(v)
		s.update(func(r *record.Record) { r.Output = v })
	}
}

// SetAttribute records a detail of the step. Attributes are always stored, and
// aren't masked.
func (s *Span) SetAttribute(key string, value any) {
	if s != nil {
		value = jsonvalue.Snapshot(value)
		s.update(func(r *record.Record) { r.Set(key, value) })
	}
}

// SetModel records which model served an LLM call that [Middleware] doesn't
// see, such as one to Gemini or Bedrock.
func (s *Span) SetModel(model, provider string) {
	s.update(func(r *record.Record) { r.Model, r.Provider = model, provider })
}

// SetUsage records the tokens of an LLM call, so that it is priced.
func (s *Span) SetUsage(u Usage) { s.SetProviderUsage(UsageGeneric, u) }

// SetProviderUsage records the tokens of an LLM call in a provider's own format.
func (s *Span) SetProviderUsage(kind UsageKind, usage any) {
	if s != nil {
		usage = jsonvalue.Snapshot(usage)
		s.update(func(r *record.Record) { r.Usage, r.UsageKind = usage, kind })
	}
}

// MarkFirstToken records that the first token of a streamed reply has arrived.
// Later calls do nothing.
func (s *Span) MarkFirstToken() {
	s.update(func(r *record.Record) {
		if r.FirstToken.IsZero() {
			r.FirstToken = time.Now()
		}
	})
}

// End finishes the span and queues it to be written. Pass the error that ended
// the step, or nil. Later calls do nothing.
func (s *Span) End(err error) {
	if s == nil {
		return
	}
	if err != nil {
		s.fail(record.DescribeError(err))
		return
	}
	s.finish(nil)
}

func (s *Span) fail(info *record.Error) { s.finish(info) }

func (s *Span) finish(info *record.Error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	s.ended = true
	if info != nil {
		s.rec.Status, s.rec.Err = "error", info
	}
	// Add measures with the monotonic clock, so a span can't end before it started.
	s.rec.End = s.rec.Start.Add(time.Since(s.rec.Start))
	rec := s.rec // no longer changes, so the exporter may read it without the lock
	rec.Attributes = maps.Clone(s.rec.Attributes)
	s.mu.Unlock()
	s.active.Emit(&rec, s.active.startWorker(s.ctx))
}
