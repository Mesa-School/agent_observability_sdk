"""Spans, nesting and the public decorators.

The current span lives in a ContextVar, so asyncio tasks and Promise-style
fan-out (asyncio.gather) inherit their parent automatically. Only ids are kept
in the context, never the span object, so long-lived tasks cannot leak spans.
"""

from __future__ import annotations

import functools
import inspect
import re
import time
from contextlib import contextmanager
from contextvars import ContextVar
from typing import Any, Callable, Optional, Tuple

from . import _state
from ._ids import new_id

_current: ContextVar[Optional[Tuple[str, str]]] = ContextVar(
    "llmtrace_current", default=None
)
_attrs: ContextVar[Optional[dict]] = ContextVar("llmtrace_attrs", default=None)
_suppressed: ContextVar[bool] = ContextVar("llmtrace_suppressed", default=False)


class Span:
    """One timed step. Wrappers and decorators create these; you rarely need to."""

    __slots__ = (
        "name",
        "type",
        "trace_id",
        "span_id",
        "parent_span_id",
        "start_ns",
        "end_ns",
        "first_token_ns",
        "status",
        "error",
        "provider",
        "model",
        "input",
        "output",
        "usage_raw",
        "usage_kind",
        "attributes",
        "_ctx",
        "_state",
        "_done",
    )

    def __init__(self, name: str, type: str, state: _state.State):
        parent = _current.get()
        self.span_id = new_id()
        self.trace_id = parent[0] if parent else self.span_id
        self.parent_span_id = parent[1] if parent else None
        self.name, self.type = name, type
        self.start_ns = time.time_ns()
        self.end_ns = self.first_token_ns = None
        self.status, self.error = "ok", None
        self.provider = self.model = self.input = self.output = None
        self.usage_raw = self.usage_kind = None
        self.attributes: dict = {}
        self._ctx = _attrs.get() or {}
        self._state = state
        self._done = False

    # ---- what callers record -------------------------------------------
    def set_input(self, value: Any) -> None:
        self.input = value

    def set_output(self, value: Any) -> None:
        self.output = value

    def set_attribute(self, key: str, value: Any) -> None:
        self.attributes[key] = value

    def mark_first_token(self) -> None:
        if self.first_token_ns is None:
            self.first_token_ns = time.time_ns()

    def set_model(self, model: str, provider: Optional[str] = None) -> None:
        """Record which model served this call, for a provider the wrappers do not cover."""
        self.model = model
        if provider is not None:
            self.provider = provider

    def set_usage(self, usage: Any, kind: str = "generic") -> None:
        """Record token usage so the call is priced.

        kind "generic" takes input_tokens (not counting cache reads), cache_read_tokens,
        cache_write_tokens, output_tokens and reasoning_tokens. Provider-shaped usage also
        works: "openai.chat", "openai.responses", "anthropic.messages", "gemini".
        """
        self.usage_raw = usage
        self.usage_kind = kind

    def end(self, error: Optional[BaseException] = None) -> None:
        """Finish the span and queue it. Safe to call twice; the second call does nothing."""
        if self._done:
            return
        self._done = True
        self.end_ns = time.time_ns()
        ctx, st = self._ctx, self._state
        if error is not None:
            self.status = "error"
            self.error = _error_info(error, st.capture_content)
        attributes = {
            **st.static_attributes,
            **ctx.get("metadata", {}),
            **self.attributes,
        }
        st.exporter.emit(
            {
                "project_id": st.project,
                "trace_id": self.trace_id,
                "span_id": self.span_id,
                "parent_span_id": self.parent_span_id,
                "type": self.type,
                "name": self.name,
                "start_ns": self.start_ns,
                "end_ns": self.end_ns,
                "first_token_ns": self.first_token_ns,
                "status": self.status,
                "error": self.error,
                "provider": self.provider,
                "model": self.model,
                "input": self.input,
                "output": self.output,
                "usage_raw": self.usage_raw,
                "usage_kind": self.usage_kind,
                "user_id": ctx.get("user_id"),
                "session_id": ctx.get("session_id"),
                "tags": list(ctx.get("tags", ())),
                "attributes": attributes,
            }
        )


_SAFE_CODE = re.compile(r"[A-Za-z0-9_.\-]{1,64}")


def _error_info(error: BaseException, capture_content: bool) -> dict:
    """What to keep about an exception.

    The message is content: a provider error can echo the prompt and a tool error its
    arguments, so it is kept only with capture_content, and prepare masks it like any
    other content. An API error's HTTP status and short code (rate_limit_exceeded) are
    fixed identifiers, so they are always kept.
    """
    status = getattr(error, "status_code", None)
    status = status if isinstance(status, int) and not isinstance(status, bool) else None
    code = getattr(error, "code", None) if status is not None else None
    code = code if isinstance(code, str) and _SAFE_CODE.fullmatch(code) else None
    return {
        "type": type(error).__name__,
        "status_code": status,
        "code": code,
        "message": _message(error) if capture_content else None,
    }


def _message(error: BaseException) -> str:
    try:
        return str(error)
    except Exception:  # a broken __str__ must not replace the app's own exception
        return "[message unavailable]"


class _NoopSpan:
    """Handed out when tracing is off, so user code never needs an if."""

    trace_id = None
    span_id = None

    def set_input(self, value):
        pass

    def set_output(self, value):
        pass

    def set_attribute(self, key, value):
        pass

    def mark_first_token(self):
        pass

    def set_model(self, model, provider=None):
        pass

    def set_usage(self, usage, kind="generic"):
        pass

    def end(self, error=None):
        pass


NOOP_SPAN = _NoopSpan()


def start_span(name: str, type: str = "span") -> Optional[Span]:
    """A span that is NOT made current (used by LLM wrappers, whose spans are leaves)."""
    st = _state.get()
    return Span(name, type, st) if st is not None else None


@contextmanager
def span(name: str, type: str = "span"):
    """`with llmtrace.span("retrieve", type="retriever") as s:` - nested work becomes its child."""
    st = _state.get()
    if st is None:
        yield NOOP_SPAN
        return
    sp = Span(name, type, st)
    token = _current.set((sp.trace_id, sp.span_id))
    try:
        yield sp
    except BaseException as e:
        sp.end(error=e)
        raise
    else:
        sp.end()
    finally:
        _current.reset(token)


def trace(
    fn: Optional[Callable] = None, *, name: Optional[str] = None, type: str = "span"
):
    """Decorate a function (sync or async) so each call becomes a span.

    Arguments and the return value are recorded only when init(capture_content=True).
    """

    def decorate(f: Callable) -> Callable:
        span_name = name or f.__name__

        if inspect.iscoroutinefunction(f):

            @functools.wraps(f)
            async def async_wrapper(*args, **kwargs):
                st = _state.get()
                if st is None:
                    return await f(*args, **kwargs)
                sp = Span(span_name, type, st)
                if st.capture_content:
                    sp.input = {"args": args, "kwargs": kwargs}
                token = _current.set((sp.trace_id, sp.span_id))
                try:
                    result = await f(*args, **kwargs)
                except BaseException as e:
                    sp.end(error=e)
                    raise
                finally:
                    _current.reset(token)
                if st.capture_content:
                    sp.output = result
                sp.end()
                return result

            return async_wrapper

        @functools.wraps(f)
        def wrapper(*args, **kwargs):
            st = _state.get()
            if st is None:
                return f(*args, **kwargs)
            sp = Span(span_name, type, st)
            if st.capture_content:
                sp.input = {"args": args, "kwargs": kwargs}
            token = _current.set((sp.trace_id, sp.span_id))
            try:
                result = f(*args, **kwargs)
            except BaseException as e:
                sp.end(error=e)
                raise
            finally:
                _current.reset(token)
            if st.capture_content:
                sp.output = result
            sp.end()
            return result

        return wrapper

    return decorate(fn) if fn is not None else decorate


@contextmanager
def context(
    *,
    user_id: Optional[str] = None,
    session_id: Optional[str] = None,
    tags: Optional[list] = None,
    metadata: Optional[dict] = None,
):
    """Attach user, session, tags and metadata to every span started inside the block."""
    cur = _attrs.get() or {}
    new = dict(cur)
    if user_id is not None:
        new["user_id"] = user_id
    if session_id is not None:
        new["session_id"] = session_id
    if tags:
        new["tags"] = tuple(dict.fromkeys([*cur.get("tags", ()), *tags]))
    if metadata:
        new["metadata"] = {**cur.get("metadata", {}), **metadata}
    token = _attrs.set(new)
    try:
        yield
    finally:
        _attrs.reset(token)


# ---- used by provider wrappers so one call is never recorded twice ---------
def is_suppressed() -> bool:
    return _suppressed.get()


def suppress():
    return _suppressed.set(True)


def unsuppress(token) -> None:
    _suppressed.reset(token)

