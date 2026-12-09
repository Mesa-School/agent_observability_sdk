import json
import subprocess
import sys

from helpers import row
from llmtrace.stores.jsonl import JsonlStore


def test_jsonl_store_appends_one_json_object_per_span(tmp_path):
    path = tmp_path / "spans.jsonl"
    store = JsonlStore(str(path))
    store.write_spans([row(), row()])
    store.write_spans([row()])
    lines = path.read_text(encoding="utf-8").splitlines()
    assert len(lines) == 3
    first = json.loads(lines[0])
    assert first["model"] == "gpt-6.2-sol" and first["cost_usd"] == "0.0090544"


def run_cli(*args):
    return subprocess.run([sys.executable, "-m", "llmtrace", *args], capture_output=True, text=True)


def test_cli_prints_postgres_ddl_for_a_custom_table():
    out = run_cli("ddl", "postgres", "--table", "obs.llm_spans")
    assert out.returncode == 0, out.stderr
    assert "CREATE TABLE IF NOT EXISTS obs.llm_spans" in out.stdout
    assert "llm_spans_trace" in out.stdout


def test_cli_prints_mysql_ddl():
    out = run_cli("ddl", "mysql")
    assert out.returncode == 0, out.stderr
    assert "ENGINE=InnoDB" in out.stdout


def test_cli_rejects_an_unsafe_table_name():
    out = run_cli("ddl", "postgres", "--table", "spans; DROP TABLE users")
    assert out.returncode != 0
    assert "table name" in out.stderr
