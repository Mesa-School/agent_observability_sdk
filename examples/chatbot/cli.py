r"""Chat with the agent in the terminal. Traces go to MongoDB, same as the web app.

    .venv\Scripts\python cli.py                         # interactive
    .venv\Scripts\python cli.py "what is 18% of 2450?"  # one question, then exit
"""
from __future__ import annotations

import sys
import uuid

import llmtrace
import runtime


def show(turn) -> None:
    cost = f"${turn.cost_usd:.6f}" if turn.cost_usd is not None else "cost n/a"
    tools = ", ".join(turn.tool_calls) or "no tools"
    print(f"agent> {turn.answer}")
    print(f"       [{turn.llm_calls} LLM calls | {tools} | {turn.input_tokens + turn.output_tokens:,} tokens"
          f" | {cost} | {turn.seconds:.1f}s | trace {turn.trace_id}]")


def main(argv: list[str]) -> None:
    cfg, agent, _ = runtime.start()
    session = f"cli-{uuid.uuid4().hex[:8]}"
    history: list[dict] = []
    questions = [" ".join(argv)] if argv else None
    print(f"Model {cfg.model} | traces -> MongoDB {cfg.mongo_database}.{cfg.collection} | session {session}")
    try:
        while True:
            question = questions.pop(0) if questions else (None if questions is not None else input("you> "))
            if not question or question.strip().lower() in ("exit", "quit"):
                break
            if questions is not None:
                print(f"you> {question}")
            history.append({"role": "user", "content": question})
            turn = agent.reply(history, user_id="cli-user", session_id=session)
            history.append({"role": "assistant", "content": turn.answer})
            show(turn)
    except (KeyboardInterrupt, EOFError):
        print()
    finally:
        llmtrace.flush(timeout_s=10)
        print("exporter:", llmtrace.stats())


if __name__ == "__main__":
    main(sys.argv[1:])
