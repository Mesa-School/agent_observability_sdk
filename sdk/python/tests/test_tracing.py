import asyncio
import time
import uuid

import pytest

import llmtrace
from llmtrace._ids import new_id
from llmtrace.stores.memory import MemoryStore


@pytest.fixture
def store():
    s = MemoryStore()
    llmtrace.init(store=s, project="test", flush_interval_s=0.01)
    return s


def flushed(store):
    assert llmtrace.flush(timeout_s=2)
    return store.spans


def test_new_id_is_a_time_ordered_uuid7():
    a = new_id()
    time.sleep(0.002)
    b = new_id()
    assert uuid.UUID(a).version == 7
    assert a < b


def test_trace_decorator_records_a_span(store):
    @llmtrace.trace(type="tool")
    def add(a, b):
        return a + b

    assert add(2, 3) == 5
    [s] = flushed(store)
    assert (s["name"], s["type"], s["status"], s["project_id"]) == ("add", "tool", "ok", "test")
    assert s["end_time"] >= s["start_time"]
    assert uuid.UUID(s["span_id"]).version == 7


def test_nested_spans_share_the_trace_and_link_to_their_parent(store):
    @llmtrace.trace(type="tool")
    def child():
        return 1

    @llmtrace.trace(type="agent", name="root")
    def root():
        return child()

    root()
    by = {s["name"]: s for s in flushed(store)}
    assert by["child"]["trace_id"] == by["root"]["trace_id"]
    assert by["child"]["parent_span_id"] == by["root"]["span_id"]
    assert by["root"]["parent_span_id"] is None


def test_children_started_with_asyncio_gather_attach_to_the_parent(store):
    @llmtrace.trace(type="tool")
    async def step(i):
        await asyncio.sleep(0.001)
        return i

    @llmtrace.trace(type="agent", name="root")
    async def root():
        return await asyncio.gather(step(1), step(2))

    assert asyncio.run(root()) == [1, 2]
    spans = flushed(store)
    root_span = next(s for s in spans if s["name"] == "root")
    steps = [s for s in spans if s["name"] == "step"]
    assert len(steps) == 2
    assert all(s["parent_span_id"] == root_span["span_id"] for s in steps)


def test_an_exception_marks_the_span_as_error_and_is_reraised(store):
    @llmtrace.trace
    def boom():
        raise ValueError("bad input")

    with pytest.raises(ValueError):
        boom()
    [s] = flushed(store)
    assert s["status"] == "error"
    assert s["error"] == "ValueError"


def test_an_error_message_is_content_and_is_not_stored_by_default(store):
    # Exception messages often repeat user data: a provider 400 can echo the prompt.
    with pytest.raises(ValueError):
        with llmtrace.span("lookup"):
            raise ValueError("no account for jane@example.com")
    [s] = flushed(store)
    assert s["error"] == "ValueError"
    assert "jane@example.com" not in str(s)


def content_store(**kw):
    s = MemoryStore()
    llmtrace.init(store=s, project="test", flush_interval_s=0.01, capture_content=True, **kw)
    return s


def fail_with(message):
    with pytest.raises(ValueError):
        with llmtrace.span("lookup"):
            raise ValueError(message)


def test_with_content_capture_the_error_message_goes_through_the_mask():
    s = content_store(mask=lambda v: v.replace("jane@example.com", "[email]") if isinstance(v, str) else v)
    fail_with("no account for jane@example.com")
    [span] = flushed(s)
    assert span["error"] == "ValueError: no account for [email]"


def test_a_failing_mask_redacts_the_error_message():
    def broken_mask(v):
        raise RuntimeError("mask bug")

    s = content_store(mask=broken_mask)
    fail_with("no account for jane@example.com")
    [span] = flushed(s)
    assert span["error"] == "ValueError: [redacted: mask failed]"


class Unprintable(Exception):
    def __str__(self):
        raise RuntimeError("broken __str__")


def test_an_exception_that_cannot_be_printed_is_still_reraised_unchanged():
    s = content_store()
    with pytest.raises(Unprintable):
        with llmtrace.span("lookup"):
            raise Unprintable()
    [span] = flushed(s)
    assert span["error"] == "Unprintable: [message unavailable]"


def test_a_long_error_message_is_truncated():
    s = content_store()
    fail_with("x" * 10_000)
    [span] = flushed(s)
    assert span["error"].startswith("ValueError: xxx")
    assert len(span["error"]) == 2000


def test_context_attributes_are_copied_onto_every_span(store):
    @llmtrace.trace
    def work():
        pass

    with llmtrace.context(user_id="u1", session_id="s1", tags=["prod"], metadata={"plan": "pro"}):
        work()
    [s] = flushed(store)
    assert (s["user_id"], s["session_id"], s["tags"]) == ("u1", "s1", ["prod"])
    assert s["attributes"]["plan"] == "pro"


def test_span_context_manager_records_explicit_output_and_attributes(store):
    with llmtrace.span("retrieve", type="retriever") as sp:
        sp.set_output({"docs": 3})
        sp.set_attribute("index", "faq")
    [s] = flushed(store)
    assert s["output"] == {"docs": 3}
    assert s["attributes"]["index"] == "faq"


def test_function_arguments_and_results_are_not_captured_by_default(store):
    @llmtrace.trace
    def login(password):
        return "token"

    login("hunter2")
    [s] = flushed(store)
    assert s["input"] is None and s["output"] is None


def test_function_arguments_and_results_are_captured_when_enabled():
    store = MemoryStore()
    llmtrace.init(store=store, project="test", flush_interval_s=0.01, capture_content=True)

    @llmtrace.trace
    def greet(name, punct="!"):
        return f"hi {name}{punct}"

    greet("ann", punct="?")
    [s] = flushed(store)
    assert s["input"] == {"args": ["ann"], "kwargs": {"punct": "?"}}
    assert s["output"] == "hi ann?"


def test_tracing_is_a_no_op_before_init():
    @llmtrace.trace
    def f():
        return 1

    assert f() == 1
    assert llmtrace.flush() is True


def test_a_manual_llm_span_is_priced_from_the_model_and_usage_it_records(store):
    # any provider without a wrapper: vLLM, Bedrock, a raw HTTP call
    with llmtrace.span("generate", type="llm") as s:
        s.set_model("gpt-6.2-sol", provider="vllm")
        s.set_usage({"input_tokens": 1_000_000, "output_tokens": 100_000})
    [row] = flushed(store)
    assert (row["provider"], row["model"]) == ("vllm", "gpt-6.2-sol")
    assert (row["input_tokens"], row["output_tokens"]) == (1_000_000, 100_000)
    assert row["cost_source"] == "computed" and row["cost_usd"] == 3


def test_set_model_and_usage_do_nothing_when_tracing_is_off():
    with llmtrace.span("generate", type="llm") as s:
        s.set_model("m", provider="p")
        s.set_usage({"input_tokens": 1})


def test_a_span_exposes_its_ids_so_apps_can_link_to_the_trace(store):
    with llmtrace.span("turn", type="agent") as root:
        with llmtrace.span("step") as child:
            pass
    assert root.trace_id == root.span_id and child.trace_id == root.trace_id


def test_span_ids_are_none_when_tracing_is_off():
    with llmtrace.span("turn", type="agent") as s:
        assert (s.trace_id, s.span_id) == (None, None)
