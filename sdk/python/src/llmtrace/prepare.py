"""Turns raw span records into database rows. Runs on the exporter thread, never the request path."""

from __future__ import annotations

import dataclasses
import datetime as _dt
import json
from decimal import Decimal
from typing import Any

from .cost import normalize_usage, reported_cost

COLUMNS = (
    "project_id",
    "trace_id",
    "span_id",
    "parent_span_id",
    "type",
    "name",
    "start_time",
    "end_time",
    "first_token_at",
    "status",
    "error",
    "provider",
    "model",
    "input_tokens",
    "cache_read_tokens",
    "cache_write_tokens",
    "output_tokens",
    "reasoning_tokens",
    "cost_usd",
    "cost_source",
    "price_table_version",
    "user_id",
    "session_id",
    "tags",
    "input",
    "output",
    "input_ref",
    "output_ref",
    "usage_raw",
    "attributes",
)

_UTC = _dt.timezone.utc


def _time(ns):
    return None if ns is None else _dt.datetime.fromtimestamp(ns / 1e9, tz=_UTC)


def jsonable(obj: Any, _depth: int = 0) -> Any:
    """Best-effort conversion of SDK objects (pydantic models, dataclasses, tuples) to JSON-safe values."""
    if obj is None or isinstance(obj, (str, bool, int, float)):
        return obj
    if _depth > 24:
        return "<max depth>"
    if isinstance(obj, dict):
        return {str(k): jsonable(v, _depth + 1) for k, v in obj.items()}
    if isinstance(obj, (list, tuple, set, frozenset)):
        return [jsonable(v, _depth + 1) for v in obj]
    if isinstance(obj, (_dt.datetime, _dt.date)):
        return obj.isoformat()
    if isinstance(obj, Decimal):
        return str(obj)
    if isinstance(obj, (bytes, bytearray)):
        return f"<{len(obj)} bytes>"
    dump = getattr(
        obj, "model_dump", None
    )  # pydantic v2: OpenAI and Anthropic SDK objects
    if callable(dump):
        try:
            return jsonable(dump(mode="json", exclude_none=True), _depth + 1)
        except Exception:
            pass
    if dataclasses.is_dataclass(obj) and not isinstance(obj, type):
        return jsonable(dataclasses.asdict(obj), _depth + 1)
    return repr(obj)[:1000]


def to_row(rec: dict, state) -> dict:
    row = dict.fromkeys(COLUMNS)
    for key in (
        "project_id",
        "trace_id",
        "span_id",
        "parent_span_id",
        "type",
        "name",
        "status",
        "provider",
        "model",
        "user_id",
        "session_id",
        "tags",
    ):
        row[key] = rec.get(key)
    row["error"] = _error_text(rec.get("error"), state)
    row["start_time"] = _time(rec["start_ns"])
    row["end_time"] = _time(rec["end_ns"])
    row["first_token_at"] = _time(rec.get("first_token_ns"))
    row["input"] = _content(rec.get("input"), state)
    row["output"] = _content(rec.get("output"), state)
    row["attributes"] = jsonable(rec.get("attributes") or {})
    usage_raw = jsonable(rec.get("usage_raw"))
    row["usage_raw"] = usage_raw
    _apply_usage_and_cost(row, rec, usage_raw, state)
    return row


def _content(value: Any, state) -> Any:
    """Mask first, then truncate, so a cut can never split PII past the mask."""
    v = jsonable(value)
    if v is None:
        return None
    if state.mask is not None:
        try:
            v = state.mask(v)
        except Exception:
            return "[redacted: mask failed]"
    text = json.dumps(v, ensure_ascii=False, default=str)
    if len(text) > state.max_field_chars:
        return {
            "_truncated": True,
            "chars": len(text),
            "preview": text[: state.max_field_chars],
        }
    return v


MAX_ERROR_CHARS = 2000


def _error_text(info: Any, state) -> Any:
    """Format an error as e.g. RateLimitError (status 429, code rate_limit_exceeded).

    The message is appended only with capture_content, masked first and then truncated,
    like any other content.
    """
    if not isinstance(info, dict):
        return None
    details = []
    if info.get("status_code") is not None:
        details.append(f"status {info['status_code']}")
    if info.get("code"):
        details.append(f"code {info['code']}")
    text = str(info.get("type") or "Error")
    if details:
        text += f" ({', '.join(details)})"
    message = info.get("message")
    if message is not None and state.capture_content:
        if state.mask is not None:
            try:
                message = state.mask(message)
            except Exception:
                message = "[redacted: mask failed]"
        if not isinstance(message, str):
            message = json.dumps(jsonable(message), ensure_ascii=False, default=str)
        text += f": {message}"
    return text[:MAX_ERROR_CHARS]


def _apply_usage_and_cost(row: dict, rec: dict, usage_raw: Any, state) -> None:
    usage = normalize_usage(rec.get("usage_kind"), usage_raw)
    if usage is not None:
        row["input_tokens"] = usage.input_tokens
        row["cache_read_tokens"] = usage.cache_read_tokens
        row["cache_write_tokens"] = usage.cache_write_tokens
        row["output_tokens"] = usage.output_tokens
        row["reasoning_tokens"] = usage.reasoning_tokens
    reported = reported_cost(usage_raw)  # e.g. OpenRouter's usage.cost
    if reported is not None:
        row["cost_usd"] = reported
        row["cost_source"] = "reported"
    elif usage is not None:
        prices = state.prices
        attributes = rec.get("attributes") or {}
        cost = (
            prices.cost(
                rec.get("model"),
                usage,
                at=row["start_time"],
                service_tier=attributes.get("service_tier"),
            )
            if prices is not None
            else None
        )
        if cost is None:
            row["cost_source"] = "unpriced"
        else:
            row["cost_usd"] = cost
            row["cost_source"] = "computed"
            row["price_table_version"] = prices.version
    elif rec.get("type") == "llm":
        row["cost_source"] = "no_usage"


def prepare_batch(batch: list, state) -> list:
    return [to_row(rec, state) for rec in batch]
