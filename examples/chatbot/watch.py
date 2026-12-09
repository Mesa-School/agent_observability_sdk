r"""Watch spans arrive in MongoDB while you chat. Run it in a second terminal.

    .venv\Scripts\python watch.py

Each line is one span, printed as soon as the SDK's background thread writes it. A span is
written when it ends, so a turn's LLM calls and tools appear first, and the whole turn
(chat_turn) appears last. Press Ctrl+C to stop.
"""
from __future__ import annotations

import datetime as dt
import time

from pymongo import MongoClient
from pymongo.errors import OperationFailure

import settings
from traces import _num


def line(doc: dict) -> str:
    """One span as a log line: time, type, name, duration, tokens, cost, trace."""
    end = doc.get("end_time")
    clock = end.astimezone().strftime("%H:%M:%S.%f")[:-3] if end else "--:--:--.---"
    indent = "" if doc.get("parent_span_id") is None else "  "
    text = f"{clock}  {indent}{doc.get('type', ''):<5} {doc.get('name', ''):<34}"
    if end and doc.get("start_time"):
        ms = (end - doc["start_time"]).total_seconds() * 1000
        text += f" {ms:>8,.0f} ms"
    tokens_in = sum(doc.get(k) or 0 for k in ("input_tokens", "cache_read_tokens", "cache_write_tokens"))
    if doc.get("input_tokens") is not None or doc.get("output_tokens") is not None:
        text += f"  {tokens_in:,} in / {doc.get('output_tokens') or 0:,} out"
    cost = _num(doc.get("cost_usd"))
    if cost is not None:
        text += f"  ${cost:.6f}"
    if indent == "" and doc.get("user_id"):
        text += f"  user {doc['user_id']}"
    text += f"  trace {str(doc.get('trace_id', ''))[-8:]}"
    if doc.get("status") == "error":
        text += f"  ERROR {doc.get('error') or ''}"
    return text.encode("ascii", "replace").decode("ascii")


def poll_once(coll, project: str, seen: set, since: dt.datetime) -> list:
    """Spans of this project that ended after `since` and have not been returned before."""
    new = []
    for doc in coll.find({"project_id": project, "end_time": {"$gte": since}}).sort("end_time", 1):
        if doc["_id"] not in seen:
            seen.add(doc["_id"])
            new.append(doc)
    return new


def follow_changes(coll, project: str) -> None:
    """Instant: MongoDB pushes each insert to us (Atlas supports this)."""
    pipeline = [{"$match": {"operationType": "insert", "fullDocument.project_id": project}}]
    with coll.watch(pipeline) as stream:
        for change in stream:
            print(line(change["fullDocument"]), flush=True)


def follow_polling(coll, project: str, every_s: float = 1.0) -> None:
    """Fallback for servers without change streams (a standalone mongod): ask every second."""
    seen: set = set()
    while True:
        since = dt.datetime.now(dt.timezone.utc) - dt.timedelta(minutes=2)
        for doc in poll_once(coll, project, seen, since):
            print(line(doc), flush=True)
        time.sleep(every_s)


def main() -> None:
    cfg = settings.load()
    coll = MongoClient(cfg.mongo_url, tz_aware=True)[cfg.mongo_database][cfg.collection]
    print(f"Watching {cfg.mongo_database}.{cfg.collection} for project '{cfg.project}'."
          " Chat in another terminal; Ctrl+C to stop.", flush=True)
    try:
        try:
            follow_changes(coll, cfg.project)
        except OperationFailure as e:
            print(f"(live updates unavailable: {(e.details or {}).get('codeName', e.code)}; checking every second)",
                  flush=True)
            follow_polling(coll, cfg.project)
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
