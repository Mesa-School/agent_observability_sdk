"""MySQL adapter. Conversion is unit-tested; set LLMTRACE_TEST_MYSQL_URL=mysql://user:pass@host:3306/db
to run the integration tests against a real server."""
import datetime as dt
import json
import os
import uuid

import pytest

from helpers import row
from llmtrace.prepare import COLUMNS
from llmtrace.stores.mysql import MySQLStore, insert_sql, to_params

URL = os.environ.get("LLMTRACE_TEST_MYSQL_URL")


def test_params_follow_the_column_order_with_json_text_and_naive_utc_times():
    r = row()
    params = to_params(r)
    assert len(params) == len(COLUMNS)
    by = dict(zip(COLUMNS, params))
    assert json.loads(by["tags"]) == ["prod"]
    assert json.loads(by["input"]) == r["input"]
    assert by["start_time"].tzinfo is None
    assert by["start_time"] == r["start_time"].replace(tzinfo=None)


def test_times_in_other_zones_are_converted_to_utc():
    ist = dt.timezone(dt.timedelta(hours=5, minutes=30))
    start = dt.datetime(2026, 12, 8, 15, 44, 3, tzinfo=ist)
    by = dict(zip(COLUMNS, to_params(row(start_time=start))))
    assert by["start_time"] == dt.datetime(2026, 12, 8, 10, 14, 3)


def test_insert_ignores_duplicates():
    sql = insert_sql("llm_spans")
    assert sql.startswith("INSERT IGNORE INTO llm_spans (")
    assert sql.count("%s") == len(COLUMNS)


@pytest.mark.skipif(not URL, reason="set LLMTRACE_TEST_MYSQL_URL to run MySQL tests")
def test_a_retried_batch_does_not_duplicate_rows_in_mysql():
    table = f"llm_spans_{uuid.uuid4().hex[:8]}"
    s = MySQLStore.from_url(URL, table=table)
    s.migrate()
    try:
        batch = [row(), row()]
        s.write_spans(batch)
        s.write_spans(batch)
        with s._connection().cursor() as cur:
            cur.execute(f"SELECT COUNT(*) FROM {table}")
            assert cur.fetchone()[0] == 2
    finally:
        with s._connection().cursor() as cur:
            cur.execute(f"DROP TABLE IF EXISTS {table}")
        s.shutdown()
