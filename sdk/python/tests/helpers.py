"""Test-only stores that simulate slow, failing and stuck databases, plus sample rows."""
import datetime as dt
import threading
import time
from decimal import Decimal

from llmtrace._ids import new_id
from llmtrace.prepare import COLUMNS


def rec(i: int) -> dict:
    return {"span_id": f"s{i}", "name": f"span-{i}"}


def row(**overrides) -> dict:
    """A fully prepared row, as stores receive it."""
    start = dt.datetime(2026, 12, 8, 10, 14, 3, 960000, tzinfo=dt.timezone.utc)
    span_id = new_id()
    base = dict.fromkeys(COLUMNS)
    base.update(
        project_id="support", trace_id=span_id, span_id=span_id, type="llm", name="answer",
        start_time=start, end_time=start + dt.timedelta(seconds=2.32),
        first_token_at=start + dt.timedelta(seconds=0.45), status="ok", provider="openai",
        model="gpt-6.2-sol", input_tokens=2376, cache_read_tokens=1024, cache_write_tokens=0,
        output_tokens=420, reasoning_tokens=0, cost_usd=Decimal("0.0090544"),
        cost_source="computed", price_table_version="p1", user_id="u_4821", session_id="s_77f0",
        tags=["prod"], input=[{"role": "user", "content": "Where is my order?"}],
        output={"role": "assistant", "content": "It ships today."},
        usage_raw={"prompt_tokens": 3400, "completion_tokens": 420}, attributes={"finish_reason": "stop"},
    )
    base.update(overrides)
    return base


class SlowStore:
    def __init__(self, delay: float):
        self.delay = delay
        self.spans: list[dict] = []

    def write_spans(self, spans):
        time.sleep(self.delay)
        self.spans.extend(spans)


class FailingStore:
    """Fails the first `fail_times` calls, then succeeds."""

    def __init__(self, fail_times: int):
        self.fail_times = fail_times
        self.attempts = 0
        self.spans: list[dict] = []

    def write_spans(self, spans):
        self.attempts += 1
        if self.attempts <= self.fail_times:
            raise ConnectionError("database is down")
        self.spans.extend(spans)


class BlockingStore:
    """Blocks inside write_spans until release() is called."""

    def __init__(self):
        self.entered = threading.Event()
        self._release = threading.Event()
        self.spans: list[dict] = []

    def write_spans(self, spans):
        self.entered.set()
        self._release.wait(5)
        self.spans.extend(spans)

    def release(self):
        self._release.set()
