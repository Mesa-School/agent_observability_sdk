package export

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/record"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

// newTestExporter stores span ids, and runs the worker in a plain goroutine.
func newTestExporter(store *spantest.Store, change ...func(*Exporter)) *Exporter {
	e := New(store, Options{BatchSize: 256, FlushInterval: time.Second, MaxQueue: 10_000, MaxRetries: 3},
		func(r *record.Record) any { return r.SpanID })
	for _, c := range change {
		c(e)
	}
	return e
}

func emit(e *Exporter, ids ...string) {
	for _, id := range ids {
		e.Emit(&record.Record{SpanID: id}, func(work func(context.Context, time.Duration)) {
			go work(context.Background(), e.interval)
		})
	}
}

func flush(t *testing.T, e *Exporter) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if err := e.Flush(ctx); err != nil {
		t.Fatal(err)
	}
}

func seconds(times []time.Time) (gaps []float64) {
	for i := 1; i < len(times); i++ {
		gaps = append(gaps, times[i].Sub(times[i-1]).Seconds())
	}
	return gaps
}

func TestEmittingNeverWaitsForTheStore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestExporter(&spantest.Store{OnWrite: func(int) error { time.Sleep(time.Hour); return nil }})
		start := time.Now()
		for range 5000 {
			emit(e, "x")
		}
		if waited := time.Since(start); waited != 0 {
			t.Errorf("emit waited %s", waited)
		}
		time.Sleep(48 * time.Hour)
	})
}

func TestSpansAreWrittenWithinTheFlushIntervalWithoutAnExplicitFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &spantest.Store{}
		e := newTestExporter(store)
		emit(e, "a", "b")
		time.Sleep(time.Second)
		synctest.Wait()
		if got := store.Written(); !slices.Equal(got, []any{"a", "b"}) {
			t.Errorf("written = %v", got)
		}
		// synctest fails this test if the worker doesn't stop once it is idle.
	})
}

func TestAFullBatchIsWrittenWithoutWaitingForTheInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &spantest.Store{}
		e := newTestExporter(store, func(e *Exporter) { e.batchSize = 2 })
		emit(e, "a", "b")
		synctest.Wait()
		if got := store.Written(); len(got) != 2 {
			t.Errorf("written = %v before the interval passed", got)
		}
	})
}

func TestFlushWritesEverythingInBatchesNoLargerThanTheBatchSize(t *testing.T) {
	store := &spantest.Store{}
	e := newTestExporter(store, func(e *Exporter) { e.batchSize = 7 })
	for range 50 {
		emit(e, "x")
	}
	flush(t, e)
	if len(store.Written()) != 50 || slices.Max(store.Batches) > 7 {
		t.Errorf("wrote %d spans in batches of %v", len(store.Written()), store.Batches)
	}
}

func TestAFullQueueDropsNewSpansAndCountsThem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		store := &spantest.Store{OnWrite: func(int) error { <-release; return nil }}
		e := newTestExporter(store, func(e *Exporter) { e.maxQueue, e.batchSize = 5, 1 })
		emit(e, "stuck")
		synctest.Wait() // the worker is now stuck writing the first span
		for range 10 {
			emit(e, "x")
		}
		if s := e.Stats(); s.DroppedOverflow != 5 || s.Pending != 6 {
			t.Errorf("stats = %+v", s)
		}
		close(release)
		flush(t, e)
		if s := e.Stats(); s.Exported != 6 || s.Pending != 0 {
			t.Errorf("stats after the store recovered = %+v", s)
		}
	})
}

func TestAFailingStoreIsRetriedWithBackoffAndThenTheBatchIsDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &spantest.Store{OnWrite: func(int) error { return spantest.ErrDown }}
		e := newTestExporter(store)
		emit(e, "a")
		flush(t, e)
		if gaps := seconds(store.Attempts); !slices.Equal(gaps, []float64{0.5, 1, 2}) {
			t.Errorf("retried after %v seconds", gaps)
		}
		if s := e.Stats(); s.DroppedFailed != 1 || s.FailedBatches != 1 || s.Pending != 0 {
			t.Errorf("stats = %+v", s)
		}
	})
}

func TestATransientErrorIsRetriedAndSucceeds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &spantest.Store{OnWrite: func(attempt int) error {
			if attempt == 1 {
				return spantest.ErrDown
			}
			return nil
		}}
		e := newTestExporter(store)
		emit(e, "a")
		flush(t, e)
		if got := store.Written(); len(got) != 1 || len(store.Attempts) != 2 {
			t.Errorf("wrote %v in %d attempts", got, len(store.Attempts))
		}
	})
}

func TestRepeatedFailuresOpenTheBreakerUntilTheCooldownPasses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		down := true
		store := &spantest.Store{OnWrite: func(int) error {
			if down {
				return spantest.ErrDown
			}
			return nil
		}}
		e := newTestExporter(store, func(e *Exporter) { e.batchSize, e.maxRetries = 1, 0 })
		for range 9 {
			emit(e, "x")
		}
		flush(t, e)
		if s := e.Stats(); len(store.Attempts) != 5 || s.DroppedFailed != 9 {
			t.Errorf("%d attempts, stats = %+v", len(store.Attempts), s)
		}
		down = false
		time.Sleep(30 * time.Second)
		emit(e, "after")
		flush(t, e)
		if got := store.Written(); len(got) != 1 {
			t.Errorf("written after the cooldown = %v", got)
		}
	})
}

func TestAPanicInTheStoreIsTreatedAsAFailedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &spantest.Store{OnWrite: func(attempt int) error {
			if attempt == 1 {
				panic("driver bug")
			}
			return nil
		}}
		e := newTestExporter(store)
		emit(e, "a")
		flush(t, e)
		if len(store.Written()) != 1 {
			t.Error("the span was lost")
		}
	})
}

func TestASpanThatCannotBePreparedDoesNotTakeItsBatchWithIt(t *testing.T) {
	store := &spantest.Store{}
	e := newTestExporter(store, func(e *Exporter) {
		e.prepare = func(r *record.Record) any {
			if r.SpanID == "bad" {
				panic("bug")
			}
			return r.SpanID
		}
	})
	emit(e, "a", "bad", "b")
	flush(t, e)
	if got := store.Written(); !slices.Equal(got, []any{"a", "b"}) {
		t.Errorf("written = %v", got)
	}
	if s := e.Stats(); s.DroppedFailed != 1 || s.Exported != 2 {
		t.Errorf("stats = %+v", s)
	}
}

func TestFlushGivesUpWhenItsContextEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &spantest.Store{OnWrite: func(int) error { time.Sleep(time.Hour); return nil }}
		e := newTestExporter(store)
		emit(e, "a")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		start := time.Now()
		if err := e.Flush(ctx); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 5*time.Second {
			t.Errorf("flush returned %v after %s", err, time.Since(start))
		}
		time.Sleep(2 * time.Hour)
	})
}

func TestFlushDoesNotWaitForSpansEmittedAfterIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestExporter(&spantest.Store{OnWrite: func(int) error { time.Sleep(time.Second); return nil }},
			func(e *Exporter) { e.batchSize = 1 })
		emit(e, "first")
		go func() {
			for range 20 { // keeps the queue from ever being empty
				emit(e, "later")
				time.Sleep(500 * time.Millisecond)
			}
		}()
		start := time.Now()
		flush(t, e)
		if waited := time.Since(start); waited > 2*time.Second {
			t.Errorf("flush waited %s for later spans", waited)
		}
		time.Sleep(time.Minute)
	})
}

func TestAWorkerCutOffByShutdownIsReplacedByTheNextSpan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &spantest.Store{}
		e := newTestExporter(store)
		ended, cancel := context.WithCancel(t.Context())
		cancel()
		e.Emit(&record.Record{SpanID: "a"}, func(work func(context.Context, time.Duration)) { go work(ended, time.Second) })
		synctest.Wait()
		emit(e, "b")
		flush(t, e)
		if got := store.Written(); !slices.Equal(got, []any{"a", "b"}) {
			t.Errorf("written = %v", got)
		}
	})
}

func TestFlushWritesWhatAWorkerCutOffByShutdownLeftBehind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &spantest.Store{}
		e := newTestExporter(store)
		ended, cancel := context.WithCancel(t.Context())
		cancel()
		e.Emit(&record.Record{SpanID: "a"}, func(work func(context.Context, time.Duration)) { go work(ended, time.Second) })
		synctest.Wait()
		flush(t, e)
		if got := store.Written(); !slices.Equal(got, []any{"a"}) {
			t.Errorf("written = %v", got)
		}
	})
}

func TestClosingWritesWhatIsPendingAndRefusesLaterSpans(t *testing.T) {
	store := &spantest.Store{}
	e := newTestExporter(store)
	emit(e, "a")
	if err := e.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	emit(e, "late")
	if got := store.Written(); !slices.Equal(got, []any{"a"}) {
		t.Errorf("written = %v", got)
	}
	if s := e.Stats(); s.DroppedClosed != 1 {
		t.Errorf("stats = %+v", s)
	}
}

func TestConcurrentEmittersLoseNothing(t *testing.T) {
	store := &spantest.Store{}
	e := newTestExporter(store, func(e *Exporter) { e.batchSize = 16; e.interval = time.Millisecond })
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 500 {
				emit(e, "x")
			}
		})
	}
	wg.Wait()
	flush(t, e)
	if s := e.Stats(); s.Exported != 4000 || len(store.Written()) != 4000 {
		t.Errorf("stats = %+v", s)
	}
}
