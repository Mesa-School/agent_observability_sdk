from decimal import Decimal

import openai
import pytest

from agent import Agent
from conftest import MODEL, FakeOpenRouter, answer, completion, spans, tool_call

QUESTION = [{"role": "user", "content": "What is 12 times 7?"}]


def test_a_turn_with_a_tool_call_is_one_trace_with_llm_and_tool_children(store):
    router = FakeOpenRouter(completion(tool_call("calculator", {"expression": "12*7"}), cost=0.0002),
                            completion(answer("12 × 7 = 84."), cost=0.0001))
    turn = Agent(router.client(), MODEL).reply(QUESTION, user_id="u1", session_id="chat-1")

    assert turn.answer == "12 × 7 = 84."
    assert (turn.llm_calls, turn.tool_calls) == (2, ["calculator"])
    assert turn.cost_usd == pytest.approx(0.0003)

    rows = spans(store)
    root = next(s for s in rows if s["type"] == "agent")
    assert root["trace_id"] == turn.trace_id and root["parent_span_id"] is None
    assert (root["input"], root["output"]) == ("What is 12 times 7?", "12 × 7 = 84.")
    children = [s for s in rows if s is not root]
    assert sorted(s["type"] for s in children) == ["llm", "llm", "tool"]
    assert all(s["parent_span_id"] == root["span_id"] for s in children)
    assert all((s["user_id"], s["session_id"]) == ("u1", "chat-1") for s in rows)

    llm = [s for s in rows if s["type"] == "llm"]
    assert all(s["provider"] == "openrouter" and s["cost_source"] == "reported" for s in llm)
    assert sum(s["cost_usd"] for s in llm) == Decimal("0.0003")


def test_tool_results_go_back_with_the_assistant_message_and_its_reasoning(store):
    router = FakeOpenRouter(completion(tool_call("calculator", {"expression": "12*7"})),
                            completion(answer("84")))
    Agent(router.client(), MODEL).reply(QUESTION, user_id="u1", session_id="c1")
    second = router.requests[1]["messages"]
    assistant = next(m for m in second if m["role"] == "assistant")
    assert assistant["tool_calls"][0]["id"] == "call_1"
    assert assistant["reasoning_details"] == [{"type": "reasoning.encrypted", "data": "thought-signature"}]
    assert second[-1] == {"role": "tool", "tool_call_id": "call_1", "content": "84"}
    assert router.requests[0]["usage"] == {"include": True}  # ask OpenRouter for the cost


def test_a_model_that_keeps_calling_tools_is_made_to_answer(store):
    loops = [completion(tool_call("current_time", {"timezone": "UTC"}, f"call_{i}")) for i in range(3)]
    router = FakeOpenRouter(*loops, completion(answer("It is late.")))
    turn = Agent(router.client(), MODEL, max_steps=3).reply(QUESTION, user_id="u", session_id="s")
    assert turn.answer == "It is late."
    assert router.requests[-1]["tool_choice"] == "none"


def test_a_failed_llm_call_marks_the_turn_as_an_error(store):
    router = FakeOpenRouter(status=500)
    with pytest.raises(openai.InternalServerError):
        Agent(router.client(), MODEL).reply(QUESTION, user_id="u", session_id="s")
    root = next(s for s in spans(store) if s["type"] == "agent")
    assert root["status"] == "error"


def test_byok_turn_cost_includes_the_upstream_providers_bill(store):
    reply = completion(answer("Hi"), cost=0)
    reply["usage"] |= {"is_byok": True, "cost_details": {"upstream_inference_cost": 0.0011205}}
    turn = Agent(FakeOpenRouter(reply).client(), MODEL).reply(QUESTION, user_id="u", session_id="s")
    assert turn.cost_usd == pytest.approx(0.0011205)


class StuckStore:
    """A database whose writes hang until released."""

    def __init__(self):
        import threading
        self.writing, self._release, self.rows = threading.Event(), threading.Event(), []

    def write_spans(self, rows):
        self.writing.set()
        self._release.wait(10)
        self.rows.extend(rows)


def test_a_reply_never_waits_for_the_database():
    import time

    import llmtrace

    db = StuckStore()
    llmtrace.init(store=db, project="chatbot", flush_interval_s=0.01)
    turn_replies = [completion(tool_call("calculator", {"expression": "12*7"})), completion(answer("84"))]
    router = FakeOpenRouter(*turn_replies, *turn_replies)  # two turns
    agent = Agent(router.client(), MODEL)
    t0 = time.perf_counter()
    turn = agent.reply(QUESTION, user_id="u1", session_id="chat-1")
    assert db.writing.wait(2)  # the background thread is stuck in a write...
    second = agent.reply(QUESTION, user_id="u1", session_id="chat-1")  # ...and replies still come back
    elapsed = time.perf_counter() - t0
    assert (turn.answer, second.answer) == ("84", "84")
    assert elapsed < 1.0
    assert llmtrace.stats()["pending"] > 0
    db._release.set()
    assert llmtrace.flush(timeout_s=5)
    assert len(db.rows) == 2 * 4  # every step of both turns arrives once the database recovers
