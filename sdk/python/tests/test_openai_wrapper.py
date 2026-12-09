import asyncio
import json
from decimal import Decimal

import httpx
import openai
import pytest

import llmtrace
from llmtrace.cost import PriceTable
from llmtrace.stores.memory import MemoryStore

PRICES = PriceTable({"version": "t", "models": [
    {"id": "gpt-6.2-sol", "usd_per_million": {"input": 2.0, "cache_read": 0.1, "output": 10.0}}]})
MODEL = "gpt-6.2-sol-2026-11-01"
USAGE = {"prompt_tokens": 60000, "completion_tokens": 2000, "total_tokens": 62000,
         "prompt_tokens_details": {"cached_tokens": 50000}}
CHAT = {"id": "chatcmpl-1", "object": "chat.completion", "created": 1765000000, "model": MODEL,
        "choices": [{"index": 0, "finish_reason": "stop",
                     "message": {"role": "assistant", "content": "Hello!"}}],
        "usage": USAGE}
MESSAGES = [{"role": "user", "content": "Say hello"}]


def chunk(content=None, finish=None, usage=None, choices=True):
    c = {"id": "c1", "object": "chat.completion.chunk", "created": 1765000000, "model": MODEL, "choices": []}
    if choices:
        delta = {"role": "assistant", "content": content} if content is not None else {}
        c["choices"] = [{"index": 0, "delta": delta, "finish_reason": finish}]
    if usage:
        c["usage"] = usage
    return c


STREAM = [chunk(""), chunk("Hel"), chunk("lo!"), chunk(finish="stop"), chunk(choices=False, usage=USAGE)]


def sse(events) -> bytes:
    return ("".join(f"data: {json.dumps(e)}\n\n" for e in events) + "data: [DONE]\n\n").encode()


def handler(payload=CHAT, status=200, stream=None):
    def handle(request):
        if stream is not None:
            return httpx.Response(200, content=sse(stream), headers={"content-type": "text/event-stream"})
        return httpx.Response(status, json=payload)
    return handle


def client(h):
    return openai.OpenAI(api_key="test", base_url="http://llm.test/v1", max_retries=0,
                         http_client=httpx.Client(transport=httpx.MockTransport(h)))


def async_client(h):
    return openai.AsyncOpenAI(api_key="test", base_url="http://llm.test/v1", max_retries=0,
                              http_client=httpx.AsyncClient(transport=httpx.MockTransport(h)))


@pytest.fixture
def store():
    s = MemoryStore()
    llmtrace.init(store=s, project="t", flush_interval_s=0.01, price_table=PRICES)
    return s


@pytest.fixture
def content_store():
    s = MemoryStore()
    llmtrace.init(store=s, project="t", flush_interval_s=0.01, price_table=PRICES, capture_content=True)
    return s


def only_span(store):
    assert llmtrace.flush(timeout_s=2)
    [s] = store.spans
    return s


def test_a_chat_call_returns_the_original_response_and_records_an_llm_span(store):
    c = llmtrace.wrap(client(handler()))
    resp = c.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES, temperature=0.2)
    assert resp.choices[0].message.content == "Hello!"
    s = only_span(store)
    assert (s["type"], s["provider"], s["model"], s["status"]) == ("llm", "llm.test", MODEL, "ok")
    assert s["name"] == "chat gpt-6.2-sol"
    assert (s["input_tokens"], s["cache_read_tokens"], s["output_tokens"]) == (10000, 50000, 2000)
    assert s["cost_usd"] == Decimal("0.045")
    assert s["attributes"]["finish_reason"] == "stop"
    assert s["attributes"]["params"]["temperature"] == 0.2
    assert s["input"] is None and s["output"] is None  # content capture is off by default


def test_messages_and_reply_are_captured_when_enabled(content_store):
    c = llmtrace.wrap(client(handler()))
    c.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES)
    s = only_span(content_store)
    assert s["input"] == MESSAGES
    assert s["output"]["content"] == "Hello!"


def test_streamed_chunks_pass_through_and_the_span_gets_text_ttft_and_usage(content_store):
    c = llmtrace.wrap(client(handler(stream=STREAM)))
    stream = c.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES, stream=True,
                                       stream_options={"include_usage": True})
    chunks = list(stream)
    assert len(chunks) == 5
    assert "".join(ch.choices[0].delta.content or "" for ch in chunks if ch.choices) == "Hello!"
    s = only_span(content_store)
    assert s["output"]["content"] == "Hello!"
    assert s["first_token_at"] is not None and s["first_token_at"] >= s["start_time"]
    assert s["output_tokens"] == 2000 and s["cost_usd"] == Decimal("0.045")


def test_an_abandoned_stream_is_still_recorded(store):
    c = llmtrace.wrap(client(handler(stream=STREAM)))
    with c.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES, stream=True) as stream:
        for i, _ in enumerate(stream):
            if i == 1:
                break
    s = only_span(store)
    assert s["status"] == "ok"
    assert s["attributes"]["stream_incomplete"] is True
    assert s["cost_source"] == "no_usage"  # usage never arrived: cost is unknown, not guessed


def test_an_api_error_marks_the_span_and_is_reraised(store):
    c = llmtrace.wrap(client(handler({"error": {"message": "boom", "type": "server_error"}}, status=500)))
    with pytest.raises(openai.InternalServerError):
        c.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES)
    s = only_span(store)
    assert s["status"] == "error"
    assert s["error"] == "InternalServerError (status 500)"


def test_an_api_error_keeps_its_status_and_code_but_not_its_message(store):
    body = {"error": {"message": "Rate limit reached for org-7Qx on behalf of jane@example.com",
                      "type": "requests", "code": "rate_limit_exceeded"}}
    c = llmtrace.wrap(client(handler(body, status=429)))
    with pytest.raises(openai.RateLimitError):
        c.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES)
    s = only_span(store)
    assert s["error"] == "RateLimitError (status 429, code rate_limit_exceeded)"


def test_with_content_capture_an_api_error_also_keeps_its_message(content_store):
    body = {"error": {"message": "Rate limit reached", "type": "requests", "code": "rate_limit_exceeded"}}
    c = llmtrace.wrap(client(handler(body, status=429)))
    with pytest.raises(openai.RateLimitError):
        c.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES)
    s = only_span(content_store)
    assert s["error"].startswith("RateLimitError (status 429, code rate_limit_exceeded): ")
    assert "Rate limit reached" in s["error"]


def test_wrapping_twice_still_records_one_span(store):
    c = llmtrace.wrap(llmtrace.wrap(client(handler())))
    c.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES)
    only_span(store)


def test_an_llm_call_inside_a_traced_function_is_its_child(store):
    c = llmtrace.wrap(client(handler()))

    @llmtrace.trace(type="agent")
    def agent():
        return c.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES)

    agent()
    assert llmtrace.flush(timeout_s=2)
    by = {s["type"]: s for s in store.spans}
    assert by["llm"]["parent_span_id"] == by["agent"]["span_id"]
    assert by["llm"]["trace_id"] == by["agent"]["trace_id"]


def test_the_async_client_records_calls_and_streams(content_store):
    async def run():
        c = llmtrace.wrap(async_client(handler()))
        await c.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES)
        cs = llmtrace.wrap(async_client(handler(stream=STREAM)))
        stream = await cs.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES, stream=True)
        return [ch async for ch in stream]

    chunks = asyncio.run(run())
    assert len(chunks) == 5
    assert llmtrace.flush(timeout_s=2)
    assert len(content_store.spans) == 2
    assert all(s["output"]["content"] == "Hello!" for s in content_store.spans)


def test_the_responses_api_is_traced(store):
    payload = {"id": "resp_1", "object": "response", "created_at": 1765000000, "model": "gpt-6.2-sol",
               "status": "completed",
               "output": [{"type": "message", "id": "m1", "role": "assistant", "status": "completed",
                           "content": [{"type": "output_text", "text": "Hi!", "annotations": []}]}],
               "usage": {"input_tokens": 100, "output_tokens": 20, "total_tokens": 120,
                         "input_tokens_details": {"cached_tokens": 0, "cache_write_tokens": 0},
                         "output_tokens_details": {"reasoning_tokens": 5}}}
    c = llmtrace.wrap(client(handler(payload)))
    c.responses.create(model="gpt-6.2-sol", input="hi")
    s = only_span(store)
    assert s["name"] == "responses gpt-6.2-sol"
    assert (s["input_tokens"], s["output_tokens"], s["reasoning_tokens"]) == (100, 20, 5)


def test_a_wrapped_client_works_when_tracing_is_off():
    c = llmtrace.wrap(client(handler()))
    assert c.chat.completions.create(model="gpt-6.2-sol", messages=MESSAGES).choices[0].message.content == "Hello!"


def test_an_openrouter_client_records_openrouter_its_upstream_provider_and_reported_cost(store):
    routed = {**CHAT, "provider": "Google", "usage": {**USAGE, "cost": 0.00042}}
    c = openai.OpenAI(api_key="test", base_url="https://openrouter.ai/api/v1", max_retries=0,
                      http_client=httpx.Client(transport=httpx.MockTransport(handler(routed))))
    llmtrace.wrap(c).chat.completions.create(model="google/gemini-3.7-flash", messages=MESSAGES)
    s = only_span(store)
    assert (s["provider"], s["attributes"]["upstream_provider"]) == ("openrouter", "Google")
    assert (s["cost_source"], s["cost_usd"]) == ("reported", Decimal("0.00042"))


def test_the_default_openai_endpoint_is_recorded_as_openai(store):
    c = openai.OpenAI(api_key="test", max_retries=0,
                      http_client=httpx.Client(transport=httpx.MockTransport(handler())))
    llmtrace.wrap(c).chat.completions.create(model=MODEL, messages=MESSAGES)
    assert only_span(store)["provider"] == "openai"
