"""MongoDB store (pymongo): `pip install "llmtrace[mongo]"`.

    store = MongoStore.from_url("mongodb://db:27017", database="observability")
    store.migrate()                      # indexes; optional TTL with ttl_days=
    llmtrace.init(store=store)

Each span is one document whose _id is the span id, so a retried batch hits
duplicate-key errors (code 11000) that are ignored, while the rest of the batch
is still written (ordered=False).
"""
from __future__ import annotations

from decimal import Decimal
from typing import Sequence

from ..prepare import COLUMNS

_DUPLICATE_KEY = 11000


def to_document(row: dict) -> dict:
    from bson.decimal128 import Decimal128

    doc = {"_id": row["span_id"]}
    for c in COLUMNS:
        if c == "span_id":
            continue
        v = row.get(c)
        if v is None:
            continue
        if isinstance(v, Decimal):
            v = Decimal128(v)
        doc[c] = v
    return doc


class MongoStore:
    def __init__(self, client, *, database: str = "llmtrace", collection: str = "llm_spans",
                 ttl_days: int | None = None):
        self.client = client
        self.collection = client[database][collection]
        self.ttl_days = ttl_days

    @classmethod
    def from_url(cls, url: str, **kwargs) -> "MongoStore":
        import pymongo

        # connect=False: sockets open on first write, on the exporter thread, after any fork
        return cls(pymongo.MongoClient(url, connect=False, appname="llmtrace"), **kwargs)

    def migrate(self) -> None:
        c = self.collection
        c.create_index([("project_id", 1), ("trace_id", 1)], name="project_trace")
        c.create_index([("project_id", 1), ("start_time", -1)], name="project_time")
        c.create_index([("project_id", 1), ("user_id", 1), ("start_time", -1)], name="project_user_time")
        c.create_index([("project_id", 1), ("session_id", 1), ("start_time", -1)],
                       name="project_session_time")
        if self.ttl_days:
            c.create_index("start_time", name="ttl_start_time",
                           expireAfterSeconds=int(self.ttl_days * 86400))

    def write_spans(self, spans: Sequence[dict]) -> None:
        if not spans:
            return
        from pymongo.errors import BulkWriteError

        try:
            self.collection.insert_many([to_document(s) for s in spans], ordered=False)
        except BulkWriteError as e:
            errors = e.details.get("writeErrors", [])
            if (not errors or e.details.get("writeConcernErrors")
                    or any(err.get("code") != _DUPLICATE_KEY for err in errors)):
                raise

    def shutdown(self) -> None:
        pass  # the client may be shared with the application; its owner closes it
