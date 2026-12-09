"""The live span watcher, run against real agent spans in an in-memory MongoDB."""
import datetime as dt

import mongomock
import pytest

import llmtrace
import watch
from agent import Agent
from conftest import MODEL, FakeOpenRouter, answer, completion, tool_call
from llmtrace.stores import MongoStore

SINCE = dt.datetime(2000, 1, 1, tzinfo=dt.timezone.utc)


@pytest.fixture
def collection():
    store = MongoStore(mongomock.MongoClient(tz_aware=True), database="agent_observability")
    store.migrate()
    llmtrace.init(store=store, project="chatbot", capture_content=True, flush_interval_s=0.01)
    calc = FakeOpenRouter(completion(tool_call("calculator", {"expression": "12*7"}), cost=0.0002),
                          completion(answer("84"), cost=0.0001))
    Agent(calc.client(), MODEL).reply([{"role": "user", "content": "12*7?"}], user_id="asha", session_id="c1")
    assert llmtrace.flush(timeout_s=2)
    return store.collection


def test_polling_returns_each_span_once(collection):
    seen = set()
    first = watch.poll_once(collection, "chatbot", seen, since=SINCE)
    assert sorted(d["name"] for d in first) == sorted(
        [f"chat {MODEL}", "calculator", f"chat {MODEL}", "chat_turn"])
    assert watch.poll_once(collection, "chatbot", seen, since=SINCE) == []


def test_polling_ignores_other_projects(collection):
    assert watch.poll_once(collection, "another-app", set(), since=SINCE) == []


def spans_by_name(collection):
    return {d["name"]: d for d in collection.find()}


def test_an_llm_line_shows_model_timing_tokens_and_cost(collection):
    llm = next(d for d in collection.find({"type": "llm"}) if d.get("cost_usd") is not None
               and float(str(d["cost_usd"])) == 0.0002)
    text = watch.line(llm)
    assert f"chat {MODEL}" in text
    assert " ms" in text and " in / " in text and " out" in text
    assert "$0.000200" in text


def test_a_tool_line_has_no_tokens_or_cost(collection):
    text = watch.line(spans_by_name(collection)["calculator"])
    assert "calculator" in text
    assert "$" not in text and " in / " not in text


def test_the_turn_line_names_the_user_and_child_lines_are_indented(collection):
    spans = spans_by_name(collection)
    root, child = watch.line(spans["chat_turn"]), watch.line(spans["calculator"])
    assert "user asha" in root
    assert root.split("  ", 1)[1].startswith("agent")
    assert child.split("  ", 1)[1].startswith("  tool")


def test_a_failed_span_shows_its_error(collection):
    failed = {**spans_by_name(collection)["calculator"], "status": "error",
              "error": "RateLimitError (status 429, code rate_limit_exceeded)"}
    assert "ERROR RateLimitError (status 429, code rate_limit_exceeded)" in watch.line(failed)


def test_lines_are_plain_ascii_for_the_windows_console(collection):
    for doc in collection.find():
        watch.line(doc).encode("ascii")
