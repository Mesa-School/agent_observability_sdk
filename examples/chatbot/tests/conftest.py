import json
import sys
from pathlib import Path

import httpx2 as httpx  # the HTTP client openai 3.x is built on
import openai
import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import llmtrace  # noqa: E402
from llmtrace.stores.memory import MemoryStore  # noqa: E402

MODEL = "google/gemini-3.7-flash"


@pytest.fixture(autouse=True)
def _tracing_off_between_tests():
    llmtrace.shutdown()
    yield
    llmtrace.shutdown()


@pytest.fixture
def store():
    s = MemoryStore()
    llmtrace.init(store=s, project="chatbot", capture_content=True, flush_interval_s=0.01)
    return s


def spans(store):
    assert llmtrace.flush(timeout_s=2)
    return store.spans


def completion(message: dict, *, cost=0.0001, prompt_tokens=100, completion_tokens=20) -> dict:
    finish = "tool_calls" if message.get("tool_calls") else "stop"
    return {"id": "gen-1", "object": "chat.completion", "created": 1765000000, "model": MODEL,
            "provider": "Google",
            "choices": [{"index": 0, "finish_reason": finish, "message": message}],
            "usage": {"prompt_tokens": prompt_tokens, "completion_tokens": completion_tokens,
                      "total_tokens": prompt_tokens + completion_tokens, "cost": cost}}


def tool_call(name: str, arguments: dict, call_id: str = "call_1") -> dict:
    return {"role": "assistant", "content": None,
            "tool_calls": [{"id": call_id, "type": "function",
                            "function": {"name": name, "arguments": json.dumps(arguments)}}],
            # Gemini via OpenRouter: must be sent back with the tool results
            "reasoning_details": [{"type": "reasoning.encrypted", "data": "thought-signature"}]}


def answer(text: str) -> dict:
    return {"role": "assistant", "content": text}


class FakeOpenRouter:
    """Serves queued chat completions and keeps every request body."""

    def __init__(self, *responses, status: int = 200):
        self.responses = list(responses)
        self.status = status
        self.requests: list[dict] = []

    def __call__(self, request: httpx.Request) -> httpx.Response:
        self.requests.append(json.loads(request.content))
        if self.status != 200:
            return httpx.Response(self.status, json={"error": {"message": "upstream failed"}})
        return httpx.Response(200, json=self.responses.pop(0))

    def client(self):
        return llmtrace.wrap(openai.OpenAI(
            api_key="test", base_url="https://openrouter.ai/api/v1", max_retries=0,
            http_client=httpx.Client(transport=httpx.MockTransport(self))))
