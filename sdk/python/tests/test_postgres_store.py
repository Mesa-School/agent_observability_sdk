"""Integration tests: run with LLMTRACE_TEST_PG_DSN=postgresql://user:pass@host:port/db.

COPY needs a real PostgreSQL server; set LLMTRACE_TEST_PG_COPY=1 to include it.
"""
import os
import uuid
from decimal import Decimal

import pytest

import llmtrace
from helpers import row

DSN = os.environ.get("LLMTRACE_TEST_PG_DSN")
pytestmark = pytest.mark.skipif(not DSN, reason="set LLMTRACE_TEST_PG_DSN to run PostgreSQL tests")


@pytest.fixture
def store():
    from llmtrace.stores.postgres import PostgresStore

    table = f"llm_spans_{uuid.uuid4().hex[:8]}"
    s = PostgresStore.from_dsn(DSN, table=table)
    s.migrate()
    yield s
    with s.pool.connection() as conn:
        conn.execute(f"DROP TABLE IF EXISTS {table}")
    s.shutdown()


def fetch(store, sql="SELECT * FROM {t} ORDER BY start_time"):
    with store.pool.connection() as conn:
        cur = conn.execute(sql.format(t=store.table))
        cols = [c.name for c in cur.description]
        return [dict(zip(cols, r)) for r in cur.fetchall()]


def test_migrate_is_safe_to_run_twice(store):
    store.migrate()
    assert fetch(store) == []


def test_rows_round_trip_with_json_arrays_decimals_and_times(store):
    r = row()
    store.write_spans([r])
    [got] = fetch(store)
    assert str(got["span_id"]) == r["span_id"]
    assert got["tags"] == ["prod"]
    assert got["input"] == r["input"] and got["output"] == r["output"]
    assert got["cost_usd"] == Decimal("0.0090544")
    assert got["start_time"] == r["start_time"]
    assert got["attributes"] == {"finish_reason": "stop"}


def test_a_retried_batch_does_not_duplicate_rows(store):
    batch = [row(), row()]
    store.write_spans(batch)
    store.write_spans(batch)
    assert len(fetch(store)) == 2


def test_null_content_and_empty_tags_are_stored(store):
    store.write_spans([row(input=None, output=None, tags=[], cost_usd=None)])
    [got] = fetch(store)
    assert got["input"] is None and got["tags"] == [] and got["cost_usd"] is None


def test_nul_characters_are_stripped_instead_of_failing_the_batch(store):
    # PostgreSQL text and jsonb reject \x00; one bad span must not sink its whole batch
    store.write_spans([row(input={"file": "a\x00b"}, error="bad\x00byte"), row()])
    rows = fetch(store)
    assert len(rows) == 2
    bad = next(r for r in rows if r["error"])
    assert bad["input"] == {"file": "ab"} and bad["error"] == "badbyte"


def test_a_forked_child_opens_its_own_pool_and_leaves_the_parents_alone(store, monkeypatch):
    parent_pool = store.pool
    monkeypatch.setattr(os, "getpid", lambda: -1)
    child_pool = store.pool
    assert child_pool is not parent_pool
    assert not parent_pool.closed  # closing it would end the parent's sessions
    store.write_spans([row()])
    assert len(fetch(store)) == 1
    monkeypatch.undo()
    parent_pool.close()
    child_pool.close()


def test_a_large_batch_is_split_under_the_parameter_limit(store):
    store.write_spans([row() for _ in range(2500)])
    assert fetch(store, "SELECT count(*) AS n FROM {t}")[0]["n"] == 2500


def test_traced_calls_land_in_postgres_end_to_end(store):
    llmtrace.init(store=store, project="e2e", flush_interval_s=0.01)

    @llmtrace.trace(type="tool")
    def lookup(order_id):
        return "shipped"

    @llmtrace.trace(type="agent")
    def agent():
        return lookup(42)

    with llmtrace.context(user_id="u1"):
        agent()
    assert llmtrace.flush(timeout_s=5)
    rows = fetch(store)
    assert {r["name"] for r in rows} == {"agent", "lookup"}
    assert all(r["user_id"] == "u1" and r["project_id"] == "e2e" for r in rows)


@pytest.mark.skipif(not os.environ.get("LLMTRACE_TEST_PG_COPY"), reason="COPY needs a real PostgreSQL")
def test_copy_method_is_idempotent_too():
    from llmtrace.stores.postgres import PostgresStore

    table = f"llm_spans_{uuid.uuid4().hex[:8]}"
    s = PostgresStore.from_dsn(DSN, table=table, method="copy")
    s.migrate()
    try:
        batch = [row(), row()]
        s.write_spans(batch)
        s.write_spans(batch)
        assert fetch(s, "SELECT count(*) AS n FROM {t}")[0]["n"] == 2
    finally:
        with s.pool.connection() as conn:
            conn.execute(f"DROP TABLE IF EXISTS {table}")
        s.shutdown()
