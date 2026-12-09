"""llmtrace: non-blocking tracing for LLM calls and agents, written to your own database.

    import llmtrace
    from llmtrace.stores import PostgresStore

    llmtrace.init(store=PostgresStore.from_dsn("postgresql://tracer@db/observability"), project="support")
    client = llmtrace.wrap(OpenAI())
"""
from __future__ import annotations

import atexit
import functools
from typing import Any, Callable, Optional

from . import _state
from .cost import PriceTable
from .exporter import BackgroundExporter
from .prepare import prepare_batch
from .tracing import context, span, start_span, trace

__version__ = "0.1.0"
__all__ = ["init", "shutdown", "flush", "trace", "span", "context", "wrap", "start_span", "stats"]

_atexit_registered = False


def init(
    store,
    *,
    project: str = "default",
    capture_content: bool = False,
    batch_size: int = 256,
    flush_interval_s: float = 1.0,
    max_queue: int = 10_000,
    max_retries: int = 3,
    price_table: Any = None,
    mask: Optional[Callable[[Any], Any]] = None,
    max_field_chars: int = 20_000,
    environment: Optional[str] = None,
    release: Optional[str] = None,
) -> None:
    """Start tracing into `store`. Calling init again replaces the previous setup."""
    global _atexit_registered
    shutdown()
    static = {k: v for k, v in (("environment", environment), ("release", release)) if v}
    if price_table is None:
        price_table = PriceTable.default()
    elif isinstance(price_table, str):
        price_table = PriceTable.from_file(price_table)
    state = _state.State(project=project, capture_content=capture_content,
                         max_field_chars=max_field_chars, mask=mask, prices=price_table,
                         static_attributes=static)
    state.exporter = BackgroundExporter(
        store, batch_size=batch_size, flush_interval_s=flush_interval_s, max_queue=max_queue,
        max_retries=max_retries, prepare=functools.partial(prepare_batch, state=state))
    _state.set(state)
    if not _atexit_registered:
        atexit.register(shutdown)
        _atexit_registered = True


def flush(timeout_s: float = 5.0) -> bool:
    """Block until queued spans are written (use at the end of a serverless handler)."""
    st = _state.get()
    return True if st is None else st.exporter.flush(timeout_s)


def shutdown(timeout_s: float = 5.0) -> None:
    """Flush and stop the background thread. Tracing is off afterwards."""
    st = _state.get()
    if st is None:
        return
    _state.set(None)
    st.exporter.shutdown(timeout_s)


def stats() -> dict:
    """Counters from the exporter: emitted, exported, dropped_*, failed_batches, and pending:
    spans queued or being written right now. Computed here, so the request path pays nothing."""
    st = _state.get()
    if st is None:
        return {}
    s = dict(st.exporter.stats)
    s["pending"] = max(0, s["emitted"] - s["exported"] - s["dropped_failed"] - s["dropped_shutdown"])
    return s


def wrap(client):
    """Trace an OpenAI or Anthropic client instance (sync or async). Returns the same client."""
    from .wrappers import wrap as _wrap
    return _wrap(client)
