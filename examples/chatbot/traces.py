"""Queries behind the Traces and Costs pages. They read the llm_spans collection that the SDK writes.

Totals are grouped inside MongoDB. Latency percentiles and time buckets are worked out in Python
from a small projection, which is fine for a demo-sized collection.
"""

from __future__ import annotations

import datetime as dt
import json
import statistics
from decimal import Decimal

UTC = dt.timezone.utc


def _num(v) -> float | None:
    if v is None:
        return None
    if hasattr(v, "to_decimal"):  # bson Decimal128
        v = v.to_decimal()
    return float(v) if isinstance(v, (int, float, Decimal)) else None


def _utc(d: dt.datetime | None) -> dt.datetime | None:
    return d.replace(tzinfo=UTC) if d is not None and d.tzinfo is None else d


def _ms(start, end) -> float | None:
    return (
        None
        if start is None or end is None
        else (_utc(end) - _utc(start)).total_seconds() * 1000
    )


def preview(value, limit: int = 160) -> str:
    if value is None:
        return ""
    if isinstance(value, dict) and isinstance(value.get("content"), str):
        value = value["content"]
    text = (
        value
        if isinstance(value, str)
        else json.dumps(value, ensure_ascii=False, default=str)
    )
    return text if len(text) <= limit else text[: limit - 1] + "…"


def _count(field: str, value: str) -> dict:
    return {"$sum": {"$cond": [{"$eq": [f"${field}", value]}, 1, 0]}}


_TOTALS = {
    "spans": {"$sum": 1},
    "llm_calls": _count("type", "llm"),
    "tool_calls": _count("type", "tool"),
    "errors": _count("status", "error"),
    "input_tokens": {"$sum": "$input_tokens"},
    "output_tokens": {"$sum": "$output_tokens"},
    "cost_usd": {"$sum": "$cost_usd"},
}


def _clean(group: dict) -> dict:
    out = {k: v for k, v in group.items() if k != "_id"}
    out["cost_usd"] = _num(out.get("cost_usd")) or 0.0
    return out


def recent_traces(
    coll,
    project: str,
    *,
    limit: int = 30,
    user_id: str | None = None,
    session_id: str | None = None,
) -> list[dict]:
    """One row per trace (root span), newest first, with totals over all of its spans."""
    q = {"project_id": project, "parent_span_id": {"$exists": False}}
    if user_id:
        q["user_id"] = user_id
    if session_id:
        q["session_id"] = session_id
    roots = list(coll.find(q).sort("start_time", -1).limit(limit))
    totals = {
        g["_id"]: _clean(g)
        for g in coll.aggregate(
            [
                {
                    "$match": {
                        "project_id": project,
                        "trace_id": {"$in": [r["trace_id"] for r in roots]},
                    }
                },
                {"$group": {"_id": "$trace_id", **_TOTALS}},
            ]
        )
    }
    rows = []
    for r in roots:
        t = totals.get(r["trace_id"], {})
        rows.append(
            {
                "trace_id": r["trace_id"],
                "time": _utc(r["start_time"]),
                "user_id": r.get("user_id"),
                "session_id": r.get("session_id"),
                "name": r.get("name"),
                "question": preview(r.get("input")),
                "answer": preview(r.get("output")),
                "status": (
                    "error" if r.get("status") == "error" or t.get("errors") else "ok"
                ),
                "duration_ms": _ms(r.get("start_time"), r.get("end_time")),
                **{
                    k: t.get(k, 0)
                    for k in (
                        "spans",
                        "llm_calls",
                        "tool_calls",
                        "input_tokens",
                        "output_tokens",
                        "cost_usd",
                    )
                },
            }
        )
    return rows


def trace_spans(coll, project: str, trace_id: str) -> list[dict]:
    """Every span of one trace in start order, with its depth in the tree and offset from the start."""
    docs = list(coll.find({"project_id": project, "trace_id": trace_id}))
    # MongoDB keeps milliseconds; span ids are time-ordered (UUIDv7), so they break ties
    docs.sort(key=lambda d: (_utc(d["start_time"]), d["_id"]))
    if not docs:
        return []
    parent = {d["_id"]: d.get("parent_span_id") for d in docs}
    depth: dict = {}

    def depth_of(span_id, seen=()):
        if span_id not in depth:
            p = parent.get(span_id)
            depth[span_id] = (
                0
                if p is None or p not in parent or p in seen
                else depth_of(p, (*seen, span_id)) + 1
            )
        return depth[span_id]

    t0 = _utc(docs[0]["start_time"])
    return [
        {
            "span_id": d["_id"],
            "parent_span_id": d.get("parent_span_id"),
            "depth": depth_of(d["_id"]),
            "type": d.get("type"),
            "name": d.get("name"),
            "status": d.get("status"),
            "error": d.get("error"),
            "provider": d.get("provider"),
            "model": d.get("model"),
            "offset_ms": _ms(t0, d["start_time"]),
            "duration_ms": _ms(d["start_time"], d.get("end_time")) or 0.0,
            "time_to_first_token_ms": _ms(d["start_time"], d.get("first_token_at")),
            "input_tokens": d.get("input_tokens"),
            "cache_read_tokens": d.get("cache_read_tokens"),
            "output_tokens": d.get("output_tokens"),
            "reasoning_tokens": d.get("reasoning_tokens"),
            "cost_usd": _num(d.get("cost_usd")),
            "cost_source": d.get("cost_source"),
            "input": d.get("input"),
            "output": d.get("output"),
            "attributes": d.get("attributes") or {},
            "usage_raw": d.get("usage_raw"),
        }
        for d in docs
    ]


def overview(coll, project: str, since: dt.datetime) -> dict:
    window = {"project_id": project, "start_time": {"$gte": since}}
    [totals] = list(
        coll.aggregate([{"$match": window}, {"$group": {"_id": None, **_TOTALS}}])
    ) or [{}]
    out = _clean(totals) if totals else {k: 0 for k in _TOTALS} | {"cost_usd": 0.0}
    out["spend_usd"] = out.pop("cost_usd")
    out["turns"] = coll.count_documents(
        {**window, "parent_span_id": {"$exists": False}}
    )
    latencies = sorted(
        ms
        for d in coll.find({**window, "type": "llm"}, {"start_time": 1, "end_time": 1})
        if (ms := _ms(d["start_time"], d.get("end_time"))) is not None
    )
    out["llm_p50_ms"] = statistics.median(latencies) if latencies else None
    out["llm_p95_ms"] = (
        latencies[min(len(latencies) - 1, int(len(latencies) * 0.95))]
        if latencies
        else None
    )
    return out


def breakdown(coll, project: str, since: dt.datetime, *, by: str) -> list[dict]:
    """Spend per model (LLM spans) or per user (all spans), most expensive first."""
    if by not in ("model", "user_id"):
        raise ValueError("by must be 'model' or 'user_id'")
    match = {"project_id": project, "start_time": {"$gte": since}}
    if by == "model":
        match["type"] = "llm"
    rows = [
        {"key": g["_id"] if g["_id"] is not None else "(none)", **_clean(g)}
        for g in coll.aggregate(
            [{"$match": match}, {"$group": {"_id": f"${by}", **_TOTALS}}]
        )
    ]
    return sorted(rows, key=lambda r: r["cost_usd"], reverse=True)


def spend_over_time(
    coll, project: str, since: dt.datetime, *, bucket: str = "hour"
) -> list[dict]:
    buckets: dict = {}
    for d in coll.find(
        {"project_id": project, "type": "llm", "start_time": {"$gte": since}},
        {"start_time": 1, "cost_usd": 1},
    ):
        t = _utc(d["start_time"])
        key = (
            t.replace(minute=0, second=0, microsecond=0)
            if bucket == "hour"
            else t.replace(hour=0, minute=0, second=0, microsecond=0)
        )
        b = buckets.setdefault(key, {"time": key, "cost_usd": 0.0, "llm_calls": 0})
        b["cost_usd"] += _num(d.get("cost_usd")) or 0.0
        b["llm_calls"] += 1
    return [buckets[k] for k in sorted(buckets)]
