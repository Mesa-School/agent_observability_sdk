"""Trace real OpenAI calls into PostgreSQL.

    pip install "llmtrace[postgres]" openai
    export OPENAI_API_KEY=...
    export LLMTRACE_DSN=postgresql://llmtrace:<password>@localhost:5433/llmtrace   # infra/stage1
    python examples/quickstart.py

Anthropic works the same way: llmtrace.wrap(anthropic.Anthropic()).
"""
import os

from openai import OpenAI

import llmtrace
from llmtrace.stores import PostgresStore

MODEL = os.environ.get("OPENAI_MODEL", "gpt-6.2-sol")

llmtrace.init(
    store=PostgresStore.from_dsn(os.environ["LLMTRACE_DSN"]),
    project="quickstart",
    environment="dev",
    capture_content=True,  # store prompts and answers; leave False if they may hold personal data
)
client = llmtrace.wrap(OpenAI())


@llmtrace.trace(type="tool")
def order_status(order_id: int) -> str:
    return "shipped"


@llmtrace.trace(type="agent")
def answer(question: str) -> str:
    status = order_status(4821)
    resp = client.chat.completions.create(
        model=MODEL,
        messages=[{"role": "system", "content": f"Order 4821 status: {status}."},
                  {"role": "user", "content": question}],
    )
    return resp.choices[0].message.content


@llmtrace.trace(type="agent")
def answer_streaming(question: str) -> str:
    stream = client.chat.completions.create(
        model=MODEL,
        messages=[{"role": "user", "content": question}],
        stream=True,
        # OpenAI only reports token usage for a streamed chat completion when asked.
        # The final usage chunk has no choices, hence the `if chunk.choices` below.
        stream_options={"include_usage": True},
    )
    parts = []
    for chunk in stream:
        if chunk.choices and chunk.choices[0].delta.content:
            parts.append(chunk.choices[0].delta.content)
    return "".join(parts)


if __name__ == "__main__":
    with llmtrace.context(user_id="u_4821", session_id="s_quickstart", tags=["quickstart"]):
        print(answer("Where is my order?"))
        print(answer_streaming("Say hello in five words."))
    llmtrace.flush()
    print("exporter:", llmtrace.stats())
