"""MySQL / MariaDB store (PyMySQL): `pip install "llmtrace[mysql]"`.

    store = MySQLStore.from_url("mysql://app:secret@db:3306/app")
    store.migrate()                      # or: llmtrace migrate mysql --url ...
    llmtrace.init(store=store)

Rows go in with INSERT IGNORE, which PyMySQL's executemany turns into multi-row
statements. IGNORE skips spans already written by an earlier attempt of the same
batch; note it also lets MySQL truncate an over-long value with a warning instead
of failing the whole batch. Times are stored as UTC in DATETIME(6).
"""
from __future__ import annotations

import datetime as dt
import json
import os
from typing import Callable, Sequence
from urllib.parse import unquote, urlparse

from ..prepare import COLUMNS
from .schema import mysql_ddl, validate_table

_JSON = frozenset({"tags", "input", "output", "usage_raw", "attributes"})
_TIME = frozenset({"start_time", "end_time", "first_token_at"})
_inherited: list = []  # connections from a parent process: never closed in the child


def _naive_utc(v):
    if isinstance(v, dt.datetime) and v.tzinfo is not None:
        return v.astimezone(dt.timezone.utc).replace(tzinfo=None)
    return v


def to_params(row: dict) -> tuple:
    out = []
    for c in COLUMNS:
        v = row.get(c)
        if c in _JSON:
            if v is None and c in ("tags", "attributes"):
                v = [] if c == "tags" else {}
            v = None if v is None else json.dumps(v, ensure_ascii=False, separators=(",", ":"))
        elif c in _TIME:
            v = _naive_utc(v)
        out.append(v)
    return tuple(out)


def insert_sql(table: str) -> str:
    validate_table(table)
    return (f"INSERT IGNORE INTO {table} ({', '.join(COLUMNS)}) "
            f"VALUES ({', '.join(['%s'] * len(COLUMNS))})")


class MySQLStore:
    def __init__(self, connect: Callable, *, table: str = "llm_spans"):
        """`connect` is a zero-argument function returning a new PyMySQL connection."""
        self.table = validate_table(table)
        self._connect = connect
        self._conn = None
        self._pid = os.getpid()
        self._sql = insert_sql(self.table)

    @classmethod
    def from_url(cls, url: str, *, table: str = "llm_spans", **connect_kwargs) -> "MySQLStore":
        u = urlparse(url)
        if u.scheme not in ("mysql", "mariadb", "mysql+pymysql"):
            raise ValueError("expected a mysql://user:password@host:port/database URL")
        params = dict(host=u.hostname or "localhost", port=u.port or 3306,
                      user=unquote(u.username or ""), password=unquote(u.password or ""),
                      database=u.path.lstrip("/") or None, charset="utf8mb4", autocommit=False,
                      connect_timeout=10, read_timeout=30, write_timeout=30)
        params.update(connect_kwargs)

        def connect():
            import pymysql

            return pymysql.connect(**params)

        return cls(connect, table=table)

    def _connection(self):
        if self._conn is not None and self._pid != os.getpid():
            _inherited.append(self._conn)
            self._conn = None
        if self._conn is None:
            self._pid = os.getpid()
            self._conn = self._connect()
        else:
            self._conn.ping(reconnect=True)
        return self._conn

    def migrate(self) -> None:
        conn = self._connection()
        with conn.cursor() as cur:
            for stmt in mysql_ddl(self.table):
                cur.execute(stmt)
        conn.commit()

    def write_spans(self, spans: Sequence[dict]) -> None:
        if not spans:
            return
        conn = self._connection()
        try:
            with conn.cursor() as cur:
                cur.executemany(self._sql, [to_params(s) for s in spans])
            conn.commit()
        except Exception:
            try:
                conn.rollback()
            except Exception:
                self._conn = None  # broken connection: reconnect on the next attempt
            raise

    def shutdown(self) -> None:
        if self._conn is not None and self._pid == os.getpid():
            try:
                self._conn.close()
            finally:
                self._conn = None
