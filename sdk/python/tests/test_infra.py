"""Checks on infra/stage1 that need no Docker: the init SQL matches the SDK's schema, and
every Grafana query is valid SQL against the real table (the last needs LLMTRACE_TEST_PG_DSN)."""
import json
import os
import re
import uuid
from pathlib import Path

import pytest

from helpers import row
from llmtrace._ids import new_id
from llmtrace.stores.schema import postgres_ddl, render

STAGE1 = Path(__file__).resolve().parents[3] / "infra" / "stage1"
DASHBOARD = STAGE1 / "grafana" / "dashboards" / "llm-overview.json"
DATASOURCE_UID = "llmtrace-pg"


def dashboard():
    return json.loads(DASHBOARD.read_text(encoding="utf-8"))


def queries(dash):
    out = [(p["title"], t["rawSql"]) for p in dash["panels"] for t in p.get("targets", [])]
    out += [(v["name"], v["query"]) for v in dash["templating"]["list"] if v["type"] == "query"]
    return out


def test_init_sql_matches_the_sdk_schema():
    text = (STAGE1 / "postgres" / "init" / "01-llm_spans.sql").read_text(encoding="utf-8")
    assert text.replace("\r\n", "\n").endswith(render(postgres_ddl()))


def test_every_panel_and_variable_uses_the_provisioned_datasource():
    dash = dashboard()
    provisioned = (STAGE1 / "grafana" / "provisioning" / "datasources" / "llmtrace.yaml").read_text()
    assert f"uid: {DATASOURCE_UID}" in provisioned
    for p in dash["panels"]:
        assert p["datasource"]["uid"] == DATASOURCE_UID, p["title"]
        assert all(t["datasource"]["uid"] == DATASOURCE_UID for t in p["targets"]), p["title"]
    assert all(v["datasource"]["uid"] == DATASOURCE_UID
               for v in dash["templating"]["list"] if v["type"] == "query")


def test_panels_fit_the_grid_without_overlapping():
    cells = set()
    for p in dashboard()["panels"]:
        g = p["gridPos"]
        assert g["x"] + g["w"] <= 24, p["title"]
        mine = {(x, y) for x in range(g["x"], g["x"] + g["w"]) for y in range(g["y"], g["y"] + g["h"])}
        assert not cells & mine, f"{p['title']} overlaps another panel"
        cells |= mine


def expand(sql: str, table: str, trace_id: str) -> str:
    """Grafana's PostgreSQL macros, expanded the way Grafana does for a fixed day."""
    sql = re.sub(r"\$__timeGroupAlias\(([\w.]+),\s*\$__interval\)",
                 r'floor(extract(epoch from \1)/300)*300 AS "time"', sql)
    sql = re.sub(r"\$__timeFilter\(([\w.]+)\)",
                 r"\1 BETWEEN '2026-12-08T00:00:00Z' AND '2026-12-09T00:00:00Z'", sql)
    sql = sql.replace("${trace_id:sqlstring}", f"'{trace_id}'").replace("$project", "'support'")
    assert "$" not in sql, f"unexpanded macro in: {sql}"
    return re.sub(r"\bllm_spans\b", table, sql)


@pytest.mark.skipif(not os.environ.get("LLMTRACE_TEST_PG_DSN"), reason="set LLMTRACE_TEST_PG_DSN")
def test_every_dashboard_query_runs_against_the_span_table():
    from llmtrace.stores.postgres import PostgresStore

    table = f"llm_spans_{uuid.uuid4().hex[:8]}"
    store = PostgresStore.from_dsn(os.environ["LLMTRACE_TEST_PG_DSN"], table=table)
    store.migrate()
    root = new_id()
    store.write_spans([
        row(span_id=root, trace_id=root, type="agent", name="support_agent", model=None, provider=None,
            cost_usd=None, cost_source=None, input_tokens=None, output_tokens=None),
        row(span_id=new_id(), trace_id=root, parent_span_id=root),
        row(span_id=new_id(), trace_id=root, parent_span_id=root, status="error", error="RateLimitError"),
        row(model="mystery-model", cost_usd=None, cost_source="unpriced"),
    ])
    results = {}
    try:
        with store.pool.connection() as conn:
            for title, sql in queries(dashboard()):
                results[title] = conn.execute(expand(sql, table, root)).fetchall()
            conn.execute(f"DROP TABLE {table}")
    finally:
        store.shutdown()
    assert float(results["Spend"][0][0]) > 0
    assert len(results["Spans in the selected trace"]) == 3
    assert [r[0] for r in results["Unpriced models"]] == ["mystery-model"]
    assert any(str(root) in map(str, r) for r in results["Recent traces"])
