import time

from helpers import BlockingStore, FailingStore, SlowStore, rec
from llmtrace.exporter import BackgroundExporter
from llmtrace.stores.memory import MemoryStore


def test_emit_does_not_wait_for_a_slow_store():
    store = SlowStore(delay=0.5)
    exp = BackgroundExporter(store, batch_size=10, flush_interval_s=0.01)
    t0 = time.perf_counter()
    for i in range(1000):
        exp.emit(rec(i))
    elapsed = time.perf_counter() - t0
    exp.shutdown(timeout_s=0.1)
    assert elapsed < 0.2


def test_flush_writes_everything_in_batches_no_larger_than_batch_size():
    store = MemoryStore()
    exp = BackgroundExporter(store, batch_size=7, flush_interval_s=0.01)
    for i in range(50):
        exp.emit(rec(i))
    assert exp.flush(timeout_s=2)
    assert len(store.spans) == 50
    assert max(store.batch_sizes) <= 7
    exp.shutdown()


def test_full_queue_drops_new_spans_and_counts_them():
    store = BlockingStore()
    exp = BackgroundExporter(store, max_queue=5, batch_size=1, flush_interval_s=0.01)
    exp.emit(rec(0))
    assert store.entered.wait(2)  # worker is now stuck writing span 0
    for i in range(1, 11):
        exp.emit(rec(i))
    assert exp.stats["dropped_overflow"] == 5
    store.release()
    assert exp.flush(timeout_s=2)
    assert len(store.spans) == 6
    exp.shutdown()


def test_store_errors_never_reach_the_caller_and_batch_is_dropped_after_retries():
    store = FailingStore(fail_times=99)
    exp = BackgroundExporter(store, flush_interval_s=0.01, max_retries=2, retry_backoff_s=0)
    exp.emit(rec(1))  # must not raise
    exp.flush(timeout_s=2)
    assert store.attempts == 3  # first try + 2 retries
    assert exp.stats["dropped_failed"] == 1
    exp.shutdown()


def test_transient_store_error_is_retried_and_succeeds():
    store = FailingStore(fail_times=1)
    exp = BackgroundExporter(store, flush_interval_s=0.01, max_retries=2, retry_backoff_s=0)
    exp.emit(rec(1))
    assert exp.flush(timeout_s=2)
    assert [s["span_id"] for s in store.spans] == ["s1"]
    assert store.attempts == 2
    exp.shutdown()


def test_repeated_failures_open_the_breaker_and_skip_the_store():
    store = FailingStore(fail_times=99)
    exp = BackgroundExporter(store, batch_size=1, flush_interval_s=0.01, max_retries=0,
                             retry_backoff_s=0, breaker_threshold=2, breaker_cooldown_s=60)
    for i in range(5):
        exp.emit(rec(i))
    exp.flush(timeout_s=2)
    assert store.attempts == 2  # after 2 failed batches the store is left alone
    assert exp.stats["dropped_failed"] == 5
    exp.shutdown()


def test_shutdown_flushes_pending_spans_even_with_a_long_interval():
    store = MemoryStore()
    exp = BackgroundExporter(store, flush_interval_s=60)
    for i in range(3):
        exp.emit(rec(i))
    exp.shutdown(timeout_s=2)
    assert len(store.spans) == 3


def test_emit_after_shutdown_is_ignored():
    store = MemoryStore()
    exp = BackgroundExporter(store, flush_interval_s=0.01)
    exp.shutdown()
    exp.emit(rec(1))  # must not raise
    assert store.spans == []


def test_prepare_runs_on_the_worker_before_the_store():
    store = MemoryStore()
    exp = BackgroundExporter(store, flush_interval_s=0.01,
                             prepare=lambda batch: [{**s, "prepared": True} for s in batch])
    exp.emit(rec(1))
    exp.flush(timeout_s=2)
    assert store.spans[0]["prepared"] is True
    exp.shutdown()


def test_stats_count_spans_still_waiting_to_be_written():
    import llmtrace

    store = BlockingStore()
    llmtrace.init(store=store, project="p", flush_interval_s=0.01)
    for name in ("a", "b", "c"):
        with llmtrace.span(name):
            pass
    assert store.entered.wait(2)  # the worker is in the middle of a write
    assert llmtrace.stats()["pending"] == 3
    store.release()
    assert llmtrace.flush(timeout_s=2)
    assert llmtrace.stats()["pending"] == 0


def test_dropped_spans_are_not_pending():
    import llmtrace

    llmtrace.init(store=FailingStore(fail_times=99), project="p", flush_interval_s=0.01, max_retries=0)
    with llmtrace.span("a"):
        pass
    assert llmtrace.flush(timeout_s=2)
    assert llmtrace.stats()["dropped_failed"] == 1
    assert llmtrace.stats()["pending"] == 0
