"""Shared machinery for provider wrappers: method patching and pass-through stream proxies.

Rules every wrapper follows:
- the provider's return value (or stream) reaches the caller unchanged;
- chunks are passed on as they arrive, never buffered;
- a tracing bug is logged and swallowed, never raised into the app;
- the span is ended exactly once, whether a stream is exhausted, closed early,
  fails mid-way, or is simply dropped (garbage collection is the last resort).
"""
from __future__ import annotations

import functools
import inspect
import logging
from typing import Callable

from ..tracing import Span, is_suppressed, start_span, suppress, unsuppress

log = logging.getLogger("llmtrace")


def _safe(fn: Callable, *args) -> None:
    try:
        fn(*args)
    except Exception:
        log.debug("llmtrace: recording failed", exc_info=True)


class Accumulator:
    """Collects streamed chunks into the span. Subclasses implement add() and apply()."""

    def __init__(self, span: Span):
        self.span = span
        self.capture = span._state.capture_content

    def add(self, item) -> None:  # pragma: no cover - overridden
        pass

    def apply(self) -> None:  # pragma: no cover - overridden
        pass


class _StreamBase:
    def __init__(self, stream, span: Span, acc: Accumulator):
        self._stream = stream
        self._span = span
        self._acc = acc
        self._done = False

    def _finish(self, error=None, incomplete=False) -> None:
        if self._done:
            return
        self._done = True
        _safe(self._acc.apply)
        if incomplete and error is None:
            self._span.set_attribute("stream_incomplete", True)
        self._span.end(error=error)

    def __getattr__(self, name):  # e.g. stream.response, stream.with_streaming_response
        stream = self.__dict__.get("_stream")
        if stream is None:
            raise AttributeError(name)
        return getattr(stream, name)

    def __del__(self):
        try:
            self._finish(incomplete=True)
        except Exception:
            pass


class TracedStream(_StreamBase):
    def __init__(self, stream, span, acc):
        super().__init__(stream, span, acc)
        self._it = iter(stream)

    def __iter__(self):
        return self

    def __next__(self):
        try:
            item = next(self._it)
        except StopIteration:
            self._finish()
            raise
        except BaseException as e:
            self._finish(error=e)
            raise
        _safe(self._acc.add, item)
        return item

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        self.close()
        return False

    def close(self) -> None:
        try:
            self._stream.close()
        finally:
            self._finish(incomplete=True)


class TracedAsyncStream(_StreamBase):
    def __init__(self, stream, span, acc):
        super().__init__(stream, span, acc)
        self._it = stream.__aiter__()

    def __aiter__(self):
        return self

    async def __anext__(self):
        try:
            item = await self._it.__anext__()
        except StopAsyncIteration:
            self._finish()
            raise
        except BaseException as e:
            self._finish(error=e)
            raise
        _safe(self._acc.add, item)
        return item

    async def __aenter__(self):
        return self

    async def __aexit__(self, exc_type, exc, tb):
        await self.close()
        return False

    async def close(self) -> None:
        try:
            await self._stream.close()
        finally:
            self._finish(incomplete=True)


def patch_method(owner, attr: str, *, span_name: Callable[[dict], str],
                 on_request: Callable, on_response: Callable, accumulator: type) -> None:
    """Replace `owner.attr` (on this instance only) with a traced version."""
    original = getattr(owner, attr)
    if getattr(original, "__llmtrace__", False):
        return  # already wrapped

    # SDK methods are often wrapped by plain-def decorators, so look underneath them too
    is_async = (inspect.iscoroutinefunction(inspect.unwrap(original))
                or type(owner).__name__.startswith("Async"))
    if is_async:
        @functools.wraps(original)
        async def traced(*args, **kwargs):
            if is_suppressed():
                return await original(*args, **kwargs)
            sp = start_span(span_name(kwargs), "llm")
            if sp is None:
                return await original(*args, **kwargs)
            _safe(on_request, sp, kwargs)
            token = suppress()
            try:
                result = await original(*args, **kwargs)
            except BaseException as e:
                sp.end(error=e)
                raise
            finally:
                unsuppress(token)
            if kwargs.get("stream"):
                return TracedAsyncStream(result, sp, accumulator(sp))
            _safe(on_response, sp, result)
            sp.end()
            return result
    else:
        @functools.wraps(original)
        def traced(*args, **kwargs):
            if is_suppressed():
                return original(*args, **kwargs)
            sp = start_span(span_name(kwargs), "llm")
            if sp is None:
                return original(*args, **kwargs)
            _safe(on_request, sp, kwargs)
            token = suppress()
            try:
                result = original(*args, **kwargs)
            except BaseException as e:
                sp.end(error=e)
                raise
            finally:
                unsuppress(token)
            if kwargs.get("stream"):
                return TracedStream(result, sp, accumulator(sp))
            _safe(on_response, sp, result)
            sp.end()
            return result

    traced.__llmtrace__ = True
    setattr(owner, attr, traced)


def simple_params(kwargs: dict, names) -> dict:
    return {k: kwargs[k] for k in names
            if k in kwargs and isinstance(kwargs[k], (str, int, float, bool, dict))}


def tool_names(tools) -> list:
    names = []
    for t in tools or []:
        if isinstance(t, dict):
            names.append(t.get("name") or (t.get("function") or {}).get("name") or t.get("type"))
    return [n for n in names if n]
