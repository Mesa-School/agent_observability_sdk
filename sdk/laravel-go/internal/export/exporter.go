// Package export writes finished spans in the background, off the request path.
package export

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/record"
)

const (
	firstBackoff     = 500 * time.Millisecond
	maxBackoff       = 10 * time.Second
	breakerThreshold = 5                // failed batches in a row
	breakerCooldown  = 30 * time.Second // how long the store is then left alone
	warnEvery        = time.Minute
)

// A Store writes prepared documents. Writing one twice must be harmless,
// because a batch whose outcome is unknown is written again.
type Store interface {
	Write(ctx context.Context, docs []any) error
	Close(ctx context.Context) error
}

// An Exporter moves finished spans off the request path. Emitting one appends
// it to a bounded queue in memory, and never blocks or fails.
//
// A worker goroutine writes the queue in batches. It starts with the first span
// and stops when the queue is empty, so an idle application runs no goroutine
// and nothing has to start or stop the exporter.
type Exporter struct {
	store      Store
	prepare    func(r *record.Record) any
	batchSize  int
	interval   time.Duration
	maxQueue   int
	maxRetries int

	wake chan struct{} // holds one token: write now instead of waiting

	mu      sync.Mutex
	queue   []*record.Record
	running bool // a worker is running
	closed  bool
	counts  Stats
	// accepted and settled count spans in queue order, so a flush can wait for
	// exactly the spans that came before it.
	accepted, settled int64
	waiters           []waiter

	// Only the worker uses these, and there is at most one.
	failures     int
	breakerUntil time.Time
	lastWarning  time.Time
}

type waiter struct {
	target int64
	done   chan struct{}
}

// Stats counts what happened to the spans of this process.
type Stats struct {
	// Emitted is how many spans were queued.
	Emitted int64
	// Exported is how many reached MongoDB.
	Exported int64
	// Pending is how many are queued or being written right now.
	Pending int64
	// DroppedOverflow is how many found the queue full.
	DroppedOverflow int64
	// DroppedFailed is how many were given up on after MongoDB kept failing.
	DroppedFailed int64
	// DroppedClosed is how many came after the tracer was closed.
	DroppedClosed int64
	// FailedBatches is how many batches DroppedFailed was made of.
	FailedBatches int64
}

// Options set how much is written at once, and how much is kept waiting.
type Options struct {
	BatchSize     int
	FlushInterval time.Duration
	MaxQueue      int
	MaxRetries    int
}

// New returns an exporter that stores what prepare makes of each span.
func New(store Store, options Options, prepare func(r *record.Record) any) *Exporter {
	return &Exporter{
		store: store, prepare: prepare, wake: make(chan struct{}, 1),
		batchSize: options.BatchSize, interval: options.FlushInterval, maxQueue: options.MaxQueue, maxRetries: options.MaxRetries,
	}
}

// Emit queues a span. When no worker is running, it calls start with the
// worker, which start must run in a goroutine, passing how long to wait for
// more spans before the first write.
func (e *Exporter) Emit(r *record.Record, start func(work func(ctx context.Context, delay time.Duration))) {
	e.mu.Lock()
	switch {
	case e.closed:
		e.counts.DroppedClosed++
		e.mu.Unlock()
		return
	case len(e.queue) >= e.maxQueue:
		e.counts.DroppedOverflow++
		e.mu.Unlock()
		return
	}
	e.queue = append(e.queue, r)
	e.accepted++
	full := len(e.queue) >= e.batchSize
	starting := !e.running
	e.running = true
	e.mu.Unlock()

	if full {
		e.wakeUp()
	}
	if starting {
		start(e.work)
	}
}

func (e *Exporter) wakeUp() {
	select {
	case e.wake <- struct{}{}:
	default: // it already has a token
	}
}

// work writes batches until the queue is empty or ctx ends.
func (e *Exporter) work(ctx context.Context, delay time.Duration) {
	for {
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-e.wake:
			case <-ctx.Done():
			}
			timer.Stop()
		}
		for ctx.Err() == nil {
			batch := e.take()
			if len(batch) == 0 {
				break
			}
			e.export(ctx, batch)
		}
		e.mu.Lock()
		if len(e.queue) == 0 || ctx.Err() != nil {
			e.running = false
			e.mu.Unlock()
			return
		}
		e.mu.Unlock()
	}
}

func (e *Exporter) take() []*record.Record {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := min(len(e.queue), e.batchSize)
	batch := slices.Clone(e.queue[:n])
	clear(e.queue[:n]) // lets the spans be freed before the queue's array is
	if e.queue = e.queue[n:]; len(e.queue) == 0 {
		e.queue = nil
	}
	return batch
}

func (e *Exporter) export(ctx context.Context, batch []*record.Record) {
	var docs []any
	var err error
	if open := time.Now().Before(e.breakerUntil); !open {
		for _, r := range batch {
			if doc, prepareErr := e.prepared(r); prepareErr != nil {
				err = prepareErr // costs only this span
			} else {
				docs = append(docs, doc)
			}
		}
		if err != nil {
			e.warn("llmtrace: some spans could not be prepared and were dropped", "spans", len(batch)-len(docs), "error", err)
		}
		if len(docs) > 0 {
			if err = e.write(ctx, docs); err != nil {
				e.failed(len(docs), err)
				docs = nil
			} else {
				e.failures = 0
			}
		}
	}
	e.settle(len(batch), len(docs))
}

func (e *Exporter) prepared(r *record.Record) (doc any, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %T", p) // the value itself may hold content
		}
	}()
	return e.prepare(r), nil
}

// write tries a batch until it is stored, its retries are used up, or ctx ends.
func (e *Exporter) write(ctx context.Context, docs []any) error {
	backoff := firstBackoff
	for attempt := 0; ; attempt++ {
		err := e.writeOnce(ctx, docs)
		if err == nil || attempt >= e.maxRetries || ctx.Err() != nil {
			return err
		}
		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return err
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (e *Exporter) writeOnce(ctx context.Context, docs []any) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %T", p)
		}
	}()
	return e.store.Write(ctx, docs)
}

// failed counts a batch that was given up on. After several in a row, the store
// is left alone for a while, so a database that is down isn't hammered and the
// queue doesn't back up behind retries.
func (e *Exporter) failed(spans int, err error) {
	e.mu.Lock()
	e.counts.FailedBatches++
	e.mu.Unlock()
	if e.failures++; e.failures >= breakerThreshold {
		e.failures = 0
		e.breakerUntil = time.Now().Add(breakerCooldown)
	}
	e.warn("llmtrace: writing to MongoDB failed and the spans were dropped", "spans", spans, "error", err)
}

func (e *Exporter) warn(message string, args ...any) {
	if now := time.Now(); now.Sub(e.lastWarning) >= warnEvery {
		e.lastWarning = now
		slog.Warn(message, args...)
	}
}

// settle records the outcome of a batch and releases the flushes it completes.
func (e *Exporter) settle(spans, exported int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.settled += int64(spans)
	e.counts.Exported += int64(exported)
	e.counts.DroppedFailed += int64(spans - exported)
	e.waiters = slices.DeleteFunc(e.waiters, func(w waiter) bool {
		if w.target > e.settled {
			return false
		}
		close(w.done)
		return true
	})
}

// Flush waits until every span emitted before it is written or given up on, or
// ctx ends.
func (e *Exporter) Flush(ctx context.Context) error {
	e.mu.Lock()
	if e.settled == e.accepted {
		e.mu.Unlock()
		return nil
	}
	w := waiter{target: e.accepted, done: make(chan struct{})}
	e.waiters = append(e.waiters, w)
	starting := !e.running // a worker that shutdown cut off left spans behind
	e.running = true
	e.mu.Unlock()

	e.wakeUp()
	if starting {
		go e.work(context.Background(), 0)
	}
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		e.mu.Lock()
		e.waiters = slices.DeleteFunc(e.waiters, func(other waiter) bool { return other.done == w.done })
		e.mu.Unlock()
		return ctx.Err()
	}
}

// Close flushes, and refuses spans from then on.
func (e *Exporter) Close(ctx context.Context) error {
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	err := e.Flush(ctx)
	if closeErr := e.store.Close(ctx); err == nil {
		err = closeErr
	}
	return err
}

// Stats returns the counts so far.
func (e *Exporter) Stats() Stats {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.counts
	s.Emitted = e.accepted
	s.Pending = e.accepted - e.settled
	return s
}
