"""A small fake agent traced end to end, with no API keys and no extra packages.

    python examples/offline_demo.py                              # spans go to ./llmtrace-demo.jsonl
    LLMTRACE_DSN=postgresql://... python examples/offline_demo.py   # spans go to PostgreSQL

With the stage-1 stack running (infra/stage1), point LLMTRACE_DSN at it and open the
"LLM tracing" dashboard in Grafana to see these traces.
"""
import os
import random
import time

import llmtrace
from llmtrace.stores import JsonlStore


def make_store():
    dsn = os.environ.get("LLMTRACE_DSN")
    if dsn:
        from llmtrace.stores import PostgresStore

        store = PostgresStore.from_dsn(dsn)
        store.migrate()
        return store, "PostgreSQL table llm_spans"
    return JsonlStore("llmtrace-demo.jsonl"), "llmtrace-demo.jsonl"


def fake_llm(prompt: str, model: str = "gpt-6.2-sol") -> str:
    """Stands in for any provider call. A wrapped OpenAI/Anthropic client records all of this itself."""
    with llmtrace.span(f"chat {model}", type="llm") as s:
        s.set_model(model, provider="openai")
        s.set_input([{"role": "user", "content": prompt}])
        time.sleep(random.uniform(0.04, 0.12))  # the network round trip
        answer = f"(answer to: {prompt[:40]})"
        s.set_output({"role": "assistant", "content": answer})
        s.set_usage({"input_tokens": random.randint(300, 1500), "cache_read_tokens": 1024,
                     "output_tokens": random.randint(40, 400)})
        return answer


@llmtrace.trace(type="tool")
def lookup_order(order_id: int) -> dict:
    time.sleep(0.02)
    return {"order_id": order_id, "status": "shipped"}


@llmtrace.trace(type="agent")
def support_agent(question: str) -> str:
    fake_llm(f"Make a plan for: {question}")
    order = lookup_order(4821)
    return fake_llm(f"Answer '{question}' using {order}")


def main() -> None:
    store, where = make_store()
    llmtrace.init(store=store, project="demo", capture_content=True, environment="local")

    started = time.perf_counter()
    for i in range(5):
        with llmtrace.context(user_id=f"u_{i % 2}", session_id="s_demo", tags=["demo"]):
            support_agent("Where is my order?")
    elapsed = time.perf_counter() - started

    llmtrace.flush()
    print(f"5 agent runs in {elapsed:.2f}s; spans written to {where}")
    print("exporter:", llmtrace.stats())
    llmtrace.shutdown()


if __name__ == "__main__":
    main()
