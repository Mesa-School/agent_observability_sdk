"""The Traces and Costs pages' queries, run against an in-memory MongoDB holding real agent spans."""
import datetime as dt

import mongomock
import pytest

import llmtrace
import traces
from agent import Agent
from conftest import MODEL, FakeOpenRouter, answer, completion, tool_call
from llmtrace.stores import MongoStore


@pytest.fixture
def collection():
    store = MongoStore(mongomock.MongoClient(), database="agent_observability")
    store.migrate()
    llmtrace.init(store=store, project="chatbot", capture_content=True, flush_interval_s=0.01)
    calc = FakeOpenRouter(completion(tool_call("calculator", {"expression": "12*7"}), cost=0.0002),
                          completion(answer("84"), cost=0.0001))
    Agent(calc.client(), MODEL).reply([{"role": "user", "content": "12*7?"}], user_id="asha", session_id="c1")
    hello = FakeOpenRouter(completion(answer("Hi!"), cost=0.00005))
    Agent(hello.client(), MODEL).reply([{"role": "user", "content": "hello"}], user_id="ben", session_id="c2")
    assert llmtrace.flush(timeout_s=2)
    return store.collection


SINCE = dt.datetime(2000, 1, 1, tzinfo=dt.timezone.utc)


def test_recent_traces_lists_one_row_per_turn_newest_first(collection):
    rows = traces.recent_traces(collection, "chatbot")
    assert [r["question"] for r in rows] == ["hello", "12*7?"]
    calc = rows[1]
    assert (calc["spans"], calc["llm_calls"], calc["tool_calls"]) == (4, 2, 1)
    assert calc["cost_usd"] == pytest.approx(0.0003)
    assert calc["answer"] == "84" and calc["user_id"] == "asha" and calc["status"] == "ok"


def test_recent_traces_can_be_limited_to_one_chat(collection):
    assert [r["question"] for r in traces.recent_traces(collection, "chatbot", session_id="c1")] == ["12*7?"]


def test_trace_spans_are_in_start_order_with_their_depth(collection):
    trace_id = traces.recent_traces(collection, "chatbot", session_id="c1")[0]["trace_id"]
    rows = traces.trace_spans(collection, "chatbot", trace_id)
    assert [(r["type"], r["depth"]) for r in rows] == [("agent", 0), ("llm", 1), ("tool", 1), ("llm", 1)]
    assert rows[0]["offset_ms"] == 0 and all(r["duration_ms"] >= 0 for r in rows)
    assert rows[1]["provider"] == "openrouter" and rows[1]["cost_usd"] == pytest.approx(0.0002)


def test_overview_totals(collection):
    o = traces.overview(collection, "chatbot", SINCE)
    assert (o["turns"], o["llm_calls"], o["tool_calls"], o["errors"]) == (2, 3, 1, 0)
    assert o["spend_usd"] == pytest.approx(0.00035)
    assert o["input_tokens"] == 300 and o["output_tokens"] == 60


def test_spend_breakdowns_by_model_and_user(collection):
    by_user = {r["key"]: r for r in traces.breakdown(collection, "chatbot", SINCE, by="user_id")}
    assert by_user["asha"]["cost_usd"] == pytest.approx(0.0003)
    assert by_user["ben"]["llm_calls"] == 1
    [model] = traces.breakdown(collection, "chatbot", SINCE, by="model")
    assert model["key"] == MODEL and model["llm_calls"] == 3


def test_spend_over_time_buckets_by_hour(collection):
    [bucket] = traces.spend_over_time(collection, "chatbot", SINCE, bucket="hour")
    assert bucket["cost_usd"] == pytest.approx(0.00035) and bucket["llm_calls"] == 3
