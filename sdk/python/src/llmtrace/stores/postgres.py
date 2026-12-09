"""PostgreSQL store (psycopg 3 + psycopg_pool): `pip install "llmtrace[postgres]"`.

    store = PostgresStore.from_dsn("postgresql://app:secret@db:5432/app")
    store.migrate()                      # or: llmtrace migrate postgres --dsn ...
    llmtrace.init(store=store)

Writes are one multi-row INSERT ... ON CONFLICT DO NOTHING per chunk, so a retried
batch never duplicates rows. method="copy" stages the batch with COPY and then does
the same conflict-free INSERT; it is faster for very large batches.
"""
from __future__ import annotations

import json
import os
from typing import Any, Callable, Sequence

from ..prepare import COLUMNS
from .schema import base_name, postgres_ddl, validate_table

_JSON = frozenset({"input", "output", "usage_raw", "attributes"})
_TEXT = frozenset(COLUMNS) - _JSON - {"tags", "start_time", "end_time", "first_token_at", "cost_usd",
                                       "input_tokens", "cache_read_tokens", "cache_write_tokens",
                                       "output_tokens", "reasoning_tokens"}
_MAX_PARAMS = 65_535
_CHUNK = min(1_000, _MAX_PARAMS // len(COLUMNS))
_COLS = ", ".join(COLUMNS)

# Pools inherited from a parent process. Closing one would end the parent's sessions,
# and letting it be garbage-collected would too, so the child just keeps a reference.
_inherited: list = []


def _strip_nul(v: Any) -> Any:
    if isinstance(v, str):
        return v.replace("\x00", "")
    if isinstance(v, dict):
        return {_strip_nul(k): _strip_nul(x) for k, x in v.items()}
    if isinstance(v, list):
        return [_strip_nul(x) for x in v]
    return v


def _dumps(v: Any) -> str:
    s = json.dumps(v, ensure_ascii=False, separators=(",", ":"))
    # "\\u0000" can also appear as an escaped backslash followed by "u0000"; re-dumping is exact
    return json.dumps(_strip_nul(v), ensure_ascii=False, separators=(",", ":")) if "\\u0000" in s else s


class PostgresStore:
    def __init__(self, pool, *, table: str = "llm_spans", method: str = "insert"):
        """`pool` is a psycopg_pool.ConnectionPool, or a zero-argument function that makes one.

        Given a function, the pool is opened on first use and re-made in a forked child.
        Given a pool, you own it: open it after forking.
        """
        if method not in ("insert", "copy"):
            raise ValueError("method must be 'insert' or 'copy'")
        self.table = validate_table(table)
        self.method = method
        self._base = base_name(self.table)
        if callable(pool) and not hasattr(pool, "connection"):
            self._factory: Callable | None = pool
            self._pool = None
        else:
            self._factory = None
            self._pool = pool
        self._pid = os.getpid()
        self._statements: dict[int, str] = {}

    @classmethod
    def from_dsn(cls, dsn: str, *, table: str = "llm_spans", method: str = "insert",
                 min_size: int = 1, max_size: int = 2, **pool_kwargs) -> "PostgresStore":
        """Behind PgBouncer in transaction mode, pass kwargs={"prepare_threshold": None}."""

        def factory():
            from psycopg_pool import ConnectionPool

            return ConnectionPool(dsn, min_size=min_size, max_size=max_size, open=True,
                                  name="llmtrace", **pool_kwargs)

        return cls(factory, table=table, method=method)

    @property
    def pool(self):
        if self._factory is None:
            return self._pool
        if self._pool is not None and self._pid != os.getpid():
            _inherited.append(self._pool)
            self._pool = None
        if self._pool is None:
            self._pid = os.getpid()
            self._pool = self._factory()
        return self._pool

    def migrate(self) -> None:
        with self.pool.connection() as conn:
            for stmt in postgres_ddl(self.table):
                conn.execute(stmt)

    def write_spans(self, spans: Sequence[dict]) -> None:
        if not spans:
            return
        rows = [self._values(s) for s in spans]
        with self.pool.connection() as conn:
            if self.method == "copy":
                self._write_copy(conn, rows)
            else:
                for i in range(0, len(rows), _CHUNK):
                    chunk = rows[i:i + _CHUNK]
                    conn.execute(self._insert(len(chunk)), [v for r in chunk for v in r])

    def shutdown(self) -> None:
        if self._factory is not None and self._pool is not None and self._pid == os.getpid():
            self._pool.close()
            self._pool = None

    # ---- internals -----------------------------------------------------
    def _insert(self, n: int) -> str:
        stmt = self._statements.get(n)
        if stmt is None:
            one = "(" + ", ".join(["%s"] * len(COLUMNS)) + ")"
            stmt = (f"INSERT INTO {self.table} ({_COLS}) VALUES " + ", ".join([one] * n)
                    + " ON CONFLICT (project_id, span_id) DO NOTHING")
            if len(self._statements) < 8:
                self._statements[n] = stmt
        return stmt

    @staticmethod
    def _values(row: dict) -> list:
        from psycopg.types.json import Jsonb

        out = []
        for c in COLUMNS:
            v = row.get(c)
            if c in _JSON:
                if v is None and c == "attributes":
                    v = {}
                v = None if v is None else Jsonb(v, dumps=_dumps)
            elif c == "tags":
                v = [_strip_nul(str(t)) for t in (v or ())]
            elif c in _TEXT and isinstance(v, str) and "\x00" in v:
                v = v.replace("\x00", "")
            out.append(v)
        return out

    def _write_copy(self, conn, rows: list) -> None:
        stage = f"_llmtrace_stage_{self._base}"
        conn.execute(f"CREATE TEMP TABLE IF NOT EXISTS {stage} "
                     f"(LIKE {self.table} INCLUDING DEFAULTS) ON COMMIT DELETE ROWS")
        with conn.cursor() as cur:
            with cur.copy(f"COPY {stage} ({_COLS}) FROM STDIN") as copy:
                for r in rows:
                    copy.write_row(r)
            cur.execute(f"INSERT INTO {self.table} ({_COLS}) SELECT {_COLS} FROM {stage} "
                        "ON CONFLICT (project_id, span_id) DO NOTHING")
