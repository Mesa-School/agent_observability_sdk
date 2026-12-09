"""Moves span records off the request path.

The caller's only cost is `emit()`: a bounded in-memory append. One daemon
thread drains the queue in batches, runs `prepare` (masking, truncation,
pricing, encoding) and hands each batch to the store. Nothing here ever raises
into the application: a full queue drops and counts, a failing store is retried
a few times and then dropped, and repeated failures open a breaker so a dead
database is left alone for a while.
"""
from __future__ import annotations

import collections
import logging
import os
import threading
import time
from typing import Callable, Optional

log = logging.getLogger("llmtrace")

Prepare = Callable[[list], list]


class BackgroundExporter:
    def __init__(
        self,
        store,
        *,
        batch_size: int = 256,
        flush_interval_s: float = 1.0,
        max_queue: int = 10_000,
        max_retries: int = 3,
        retry_backoff_s: float = 0.5,
        breaker_threshold: int = 5,
        breaker_cooldown_s: float = 30.0,
        prepare: Optional[Prepare] = None,
    ):
        self.store = store
        self.batch_size = max(1, batch_size)
        self.flush_interval_s = flush_interval_s
        self.max_queue = max(1, max_queue)
        self.max_retries = max(0, max_retries)
        self.retry_backoff_s = retry_backoff_s
        self.breaker_threshold = max(1, breaker_threshold)
        self.breaker_cooldown_s = breaker_cooldown_s
        self._prepare = prepare
        self._last_warning = 0.0
        self._start()
        if hasattr(os, "register_at_fork"):
            # a forked child (gunicorn, uWSGI) gets a fresh queue and its own thread
            os.register_at_fork(after_in_child=self._start)

    def _start(self) -> None:
        self.stats = dict.fromkeys(
            ("emitted", "exported", "dropped_overflow", "dropped_failed", "dropped_closed",
             "dropped_shutdown", "failed_batches"), 0)
        self._q: collections.deque = collections.deque()
        self._wake = threading.Event()
        self._closed = False
        self._abandon = False
        self._busy = False
        self._consecutive_failures = 0
        self._breaker_until = 0.0
        self._thread = threading.Thread(target=self._run, name="llmtrace-exporter", daemon=True)
        self._thread.start()

    # ---- request path -------------------------------------------------
    def emit(self, record: dict) -> None:
        """Queue one span record. Never blocks, never raises."""
        try:
            if self._closed:
                self.stats["dropped_closed"] += 1
                return
            if len(self._q) >= self.max_queue:
                self.stats["dropped_overflow"] += 1
                return
            self._q.append(record)
            self.stats["emitted"] += 1
            if len(self._q) >= self.batch_size:
                self._wake.set()
        except Exception:  # pragma: no cover - tracing must never break the caller
            pass

    # ---- worker -------------------------------------------------------
    def _run(self) -> None:
        while True:
            self._wake.wait(self.flush_interval_s)
            self._wake.clear()
            self._drain()
            if self._closed and not self._q:
                return

    def _drain(self) -> None:
        while self._q:
            if self._abandon:
                dropped = len(self._q)
                self._q.clear()
                self.stats["dropped_shutdown"] += dropped
                return
            self._busy = True
            try:
                batch = []
                try:
                    while len(batch) < self.batch_size:
                        batch.append(self._q.popleft())
                except IndexError:
                    pass
                if batch:
                    self._export(batch)
            finally:
                self._busy = False

    def _export(self, batch: list) -> None:
        if time.monotonic() < self._breaker_until:
            self.stats["dropped_failed"] += len(batch)
            return
        try:
            rows = self._prepare(batch) if self._prepare else batch
        except Exception:
            self.stats["dropped_failed"] += len(batch)
            self._warn("llmtrace: preparing a batch failed; %d spans dropped", len(batch), exc=True)
            return
        for attempt in range(self.max_retries + 1):
            try:
                self.store.write_spans(rows)
                self.stats["exported"] += len(rows)
                self._consecutive_failures = 0
                return
            except Exception:
                if attempt < self.max_retries and self.retry_backoff_s and not self._abandon:
                    time.sleep(min(self.retry_backoff_s * (2 ** attempt), 10.0))
        self.stats["dropped_failed"] += len(batch)
        self.stats["failed_batches"] += 1
        self._consecutive_failures += 1
        if self._consecutive_failures >= self.breaker_threshold:
            self._breaker_until = time.monotonic() + self.breaker_cooldown_s
            self._consecutive_failures = 0
        self._warn("llmtrace: store write failed after %d attempts; %d spans dropped",
                   self.max_retries + 1, len(batch), exc=True)

    def _warn(self, msg: str, *args, exc: bool = False) -> None:
        now = time.monotonic()
        if now - self._last_warning >= 60:  # at most one warning a minute
            self._last_warning = now
            log.warning(msg, *args, exc_info=exc)

    # ---- lifecycle ----------------------------------------------------
    def flush(self, timeout_s: float = 5.0) -> bool:
        """Wait until everything queued so far is written. True if it finished in time."""
        deadline = time.monotonic() + timeout_s
        while True:
            if not self._q and not self._busy:
                return True
            if time.monotonic() >= deadline or not self._thread.is_alive():
                return not self._q and not self._busy
            self._wake.set()
            time.sleep(0.005)

    def shutdown(self, timeout_s: float = 5.0) -> None:
        if self._closed:
            return
        finished = self.flush(timeout_s)
        self._closed = True
        if not finished:
            self._abandon = True
        self._wake.set()
        self._thread.join(timeout=0.5 if finished else 0.1)
        close = getattr(self.store, "shutdown", None)
        if callable(close):
            try:
                close()
            except Exception:
                log.debug("llmtrace: store shutdown failed", exc_info=True)
