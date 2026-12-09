import asyncio
import json
from decimal import Decimal

import anthropic
import httpx2 as httpx  # the Anthropic SDK requires httpx2 clients
import pytest

import llmtrace
from llmtrace.cost import PriceTable
from llmtrace.stores.memory import MemoryStore

PRICES = PriceTable({"version": "t", "models": [{"id": "claude-x", "usd_per_million": {
    "input": 2.0, "cache_read": 0.1, "output": 10.0, "cache_write_5m": 2.5}}]})
USAGE = {"input_tokens": 10000, "cache_read_input_tokens": 50000, "cache_creation_input_tokens": 0,
         "output_tokens": 2000}
MESSAGE = {"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-x",
           "content": [{"type": "text", "text": "Hello!"}], "stop_reason": "end_turn",
           "stop_sequence": None, "usage": USAGE}
MESSAGES = [{"role": "user", "content": "Say hello"}]

EVENTS = [
    {"type": "message_start", "message": {**MESSAGE, "content": [], "stop_reason": None,
                                          "usage": {**USAGE, "output_tokens": 1}}},
    {"type": "content_block_start", "index": 0, "content_block": {"type": "text", "text": ""}},
    {"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": "Hel"}},
    {"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": "lo!"}},
    {"type": "content_block_stop", "index": 0},
    {"type": "message_delta", "delta": {"stop_reason": "end_turn", "stop_sequence": None},
     "usage": {"output_tokens": 2000}},
    {"type": "message_stop"},
]


def sse(events) -> bytes:
    return "".join(f"event: {e['type']}\ndata: {json.dumps(e)}\n\n" for e in events).encode()


def handler(payload=MESSAGE, status=200, stream=None):
    def handle(request):
        if stream is not None:
            return httpx.Response(200, content=sse(stream), headers={"content-type": "text/event-stream"})
        return httpx.Response(status, json=payload)
    return handle


def client(h):
    return anthropic.Anthropic(api_key="test", base_url="http://llm.test", max_retries=0,
                               http_client=httpx.Client(transport=httpx.MockTransport(h)))


def async_client(h):
    return anthropic.AsyncAnthropic(api_key="test", base_url="http://llm.test", max_retries=0,
                                    http_client=httpx.AsyncClient(transport=httpx.MockTransport(h)))


@pytest.fixture
def store():
    s = MemoryStore()
    llmtrace.init(store=s, project="t", flush_interval_s=0.01, price_table=PRICES, capture_content=True)
    return s


def only_span(store):
    assert llmtrace.flush(timeout_s=2)
    [s] = store.spans
    return s


def test_a_messages_call_records_tokens_and_cost_without_double_counting_the_cache(store):
    c = llmtrace.wrap(client(handler()))
    resp = c.messages.create(model="claude-x", max_tokens=100, messages=MESSAGES, system="Be brief")
    assert resp.content[0].text == "Hello!"
    s = only_span(store)
    assert (s["provider"], s["model"], s["name"]) == ("anthropic", "claude-x", "chat claude-x")
    assert (s["input_tokens"], s["cache_read_tokens"], s["output_tokens"]) == (10000, 50000, 2000)
    assert s["cost_usd"] == Decimal("0.045")
    assert s["attributes"]["finish_reason"] == "end_turn"
    assert s["input"] == {"system": "Be brief", "messages": MESSAGES}
    assert s["output"][0]["text"] == "Hello!"


def test_a_stream_merges_start_and_final_usage(store):
    c = llmtrace.wrap(client(handler(stream=EVENTS)))
    events = list(c.messages.create(model="claude-x", max_tokens=100, messages=MESSAGES, stream=True))
    assert len(events) == len(EVENTS)
    s = only_span(store)
    assert s["output"] == [{"type": "text", "text": "Hello!"}]
    assert (s["input_tokens"], s["cache_read_tokens"], s["output_tokens"]) == (10000, 50000, 2000)
    assert s["first_token_at"] is not None
    assert s["cost_usd"] == Decimal("0.045")


def test_cache_writes_are_priced_by_ttl(store):
    usage = {**USAGE, "cache_creation_input_tokens": 1_000_000,
             "cache_creation": {"ephemeral_5m_input_tokens": 1_000_000, "ephemeral_1h_input_tokens": 0}}
    c = llmtrace.wrap(client(handler({**MESSAGE, "usage": usage})))
    c.messages.create(model="claude-x", max_tokens=100, messages=MESSAGES)
    s = only_span(store)
    assert s["cache_write_tokens"] == 1_000_000
    assert s["cost_usd"] == Decimal("0.045") + Decimal("2.5")


def test_an_api_error_marks_the_span_and_is_reraised(store):
    err = {"type": "error", "error": {"type": "overloaded_error", "message": "busy"}}
    c = llmtrace.wrap(client(handler(err, status=529)))
    with pytest.raises(anthropic.APIStatusError):
        c.messages.create(model="claude-x", max_tokens=100, messages=MESSAGES)
    assert only_span(store)["status"] == "error"


def test_the_async_client_records_streams(store):
    async def run():
        c = llmtrace.wrap(async_client(handler(stream=EVENTS)))
        stream = await c.messages.create(model="claude-x", max_tokens=100, messages=MESSAGES, stream=True)
        return [e async for e in stream]

    assert len(asyncio.run(run())) == len(EVENTS)
    assert only_span(store)["output_tokens"] == 2000
