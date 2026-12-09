"""A tool-using chat agent on OpenRouter. Each user turn is one trace:

    chat_turn (agent)
      ├── chat google/gemini-3.7-flash   (llm: decides to call a tool)
      ├── calculator                     (tool)
      └── chat google/gemini-3.7-flash   (llm: writes the answer)
"""
from __future__ import annotations

import time
from dataclasses import dataclass, field

import llmtrace
from llmtrace.cost import reported_cost
from tools import TOOL_SPECS, run_tool

SYSTEM_PROMPT = (
    "You are a helpful assistant in a demo of agent observability. Use your tools when they help: "
    "calculator for any arithmetic, current_time for dates and times, search_docs for questions about "
    "llmtrace, tracing, costs or this chatbot. Answer briefly."
)


@dataclass
class Turn:
    answer: str = ""
    trace_id: str | None = None
    llm_calls: int = 0
    tool_calls: list[str] = field(default_factory=list)
    input_tokens: int = 0
    output_tokens: int = 0
    cost_usd: float | None = None
    seconds: float = 0.0


class Agent:
    def __init__(self, client, model: str, *, max_steps: int = 6, system_prompt: str = SYSTEM_PROMPT):
        self.client = client  # an OpenAI client pointed at OpenRouter, wrapped by llmtrace
        self.model = model
        self.max_steps = max_steps
        self.system_prompt = system_prompt

    def reply(self, history: list[dict], *, user_id: str, session_id: str) -> Turn:
        """`history` is the chat so far as {"role", "content"} messages, ending with the user's."""
        started = time.perf_counter()
        with llmtrace.context(user_id=user_id, session_id=session_id, tags=["chatbot"]):
            with llmtrace.span("chat_turn", type="agent") as root:
                root.set_input(history[-1]["content"])
                root.set_attribute("model", self.model)
                turn = Turn(trace_id=root.trace_id)
                turn.answer = self._run(history, turn)
                root.set_output(turn.answer)
        turn.seconds = time.perf_counter() - started
        return turn

    def _run(self, history: list[dict], turn: Turn) -> str:
        messages = [{"role": "system", "content": self.system_prompt}, *history]
        for _ in range(self.max_steps):
            message = self._call(messages, turn)
            if not message.tool_calls:
                return message.content or ""
            # send the assistant message back whole: Gemini needs its reasoning_details with tool results
            messages.append(message.model_dump(exclude_none=True))
            for call in message.tool_calls:
                turn.tool_calls.append(call.function.name)
                messages.append({"role": "tool", "tool_call_id": call.id,
                                 "content": run_tool(call.function.name, call.function.arguments)})
        return self._call(messages, turn, tool_choice="none").content or ""

    def _call(self, messages: list, turn: Turn, **extra):
        resp = self.client.chat.completions.create(
            model=self.model, messages=messages, tools=TOOL_SPECS,
            extra_body={"usage": {"include": True}},  # OpenRouter returns the call's cost in usage.cost
            **extra)
        turn.llm_calls += 1
        usage = resp.usage
        if usage is not None:
            turn.input_tokens += usage.prompt_tokens or 0
            turn.output_tokens += usage.completion_tokens or 0
            cost = reported_cost(usage.model_dump())  # the same rule the SDK stores
            if cost is not None:
                turn.cost_usd = (turn.cost_usd or 0.0) + float(cost)
        return resp.choices[0].message
