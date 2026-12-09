"""The agent's tools. Each call becomes a "tool" span holding its arguments and result."""
from __future__ import annotations

import ast
import datetime as dt
import json
import operator
import re
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

import llmtrace

# ---- calculator ---------------------------------------------------------------
_BINARY = {ast.Add: operator.add, ast.Sub: operator.sub, ast.Mult: operator.mul,
           ast.Div: operator.truediv, ast.FloorDiv: operator.floordiv, ast.Mod: operator.mod,
           ast.Pow: operator.pow}
_UNARY = {ast.UAdd: operator.pos, ast.USub: operator.neg}


def _eval(node):
    if isinstance(node, ast.Expression):
        return _eval(node.body)
    if isinstance(node, ast.Constant) and type(node.value) in (int, float):
        return node.value
    if isinstance(node, ast.UnaryOp) and type(node.op) in _UNARY:
        return _UNARY[type(node.op)](_eval(node.operand))
    if isinstance(node, ast.BinOp) and type(node.op) in _BINARY:
        left, right = _eval(node.left), _eval(node.right)
        if isinstance(node.op, ast.Pow) and (abs(right) > 100 or abs(left) > 1e6):
            raise ValueError("number too large")
        return _BINARY[type(node.op)](left, right)
    raise ValueError(f"only numbers and + - * / // % ** are allowed, not {type(node).__name__}")


def calculator(expression: str) -> str:
    """Evaluate plain arithmetic. Never runs code: anything but numbers and operators is refused."""
    if len(expression) > 200:
        raise ValueError("expression too long")
    value = _eval(ast.parse(expression, mode="eval"))
    return str(value) if isinstance(value, int) else f"{value:.12g}"


# ---- clock --------------------------------------------------------------------
def current_time(timezone: str = "UTC") -> str:
    try:
        tz = ZoneInfo(timezone)
    except (ZoneInfoNotFoundError, ValueError):
        raise ValueError(f"unknown time zone {timezone!r}; use an IANA name like Asia/Kolkata") from None
    return f"{dt.datetime.now(tz):%A %d %B %Y, %H:%M:%S} ({timezone})"


# ---- docs search (a stand-in for a retrieval step) -----------------------------
DOCS = [
    ("Does tracing slow down LLM calls?",
     "No. When a span ends, llmtrace appends it to an in-memory queue, which takes about 10-20 "
     "microseconds. A background thread batches spans and writes them to the database every second "
     "or every 256 spans, so the LLM call never waits for the database."),
    ("What does a trace contain?",
     "One trace per agent run. Each step is a span: the agent turn, every LLM call and every tool call. "
     "A span records timing, model, provider, token counts, cost, status, errors, and optionally the "
     "prompt and output. Spans share a trace_id and point to their parent."),
    ("How is cost calculated?",
     "If the provider reports a cost, as OpenRouter does, that cost is stored as-is (cost_source "
     "'reported'). Otherwise tokens are multiplied by a dated price table (cost_source 'computed'). "
     "Models missing from the table are marked 'unpriced'."),
    ("Which databases are supported?",
     "PostgreSQL, MySQL, MongoDB and JSON Lines files, or any object with a write_spans method. "
     "Writes are idempotent on the span id, so a retried batch never creates duplicates."),
    ("What if the database is down?",
     "The exporter retries a failed batch with backoff, then pauses writes for 30 seconds after five "
     "failures in a row. When the queue is full, new spans are dropped and counted. The application "
     "never blocks and never sees an exception from tracing."),
    ("Are prompts stored?",
     "Not by default: capture_content is off, so only timing, tokens, cost and ids are stored. Turn it "
     "on to store prompts and outputs, and pass a mask function to redact personal data first."),
    ("Where is this chatbot's data?",
     "In MongoDB, database agent_observability, collection llm_spans. Each document is one span; "
     "_id is the span id. The Traces and Costs pages of this app read from that collection."),
]
_STOP = {"the", "and", "for", "are", "does", "what", "how", "is", "my", "do", "a", "an", "of", "to", "in"}


def _words(text: str) -> set[str]:
    return {w for w in re.findall(r"[a-z0-9_]+", text.lower()) if len(w) > 2 and w not in _STOP}


def search_docs(query: str) -> str:
    q = _words(query)
    scored = sorted(((2 * len(q & _words(title)) + len(q & _words(body)), title, body)
                     for title, body in DOCS), reverse=True)
    hits = [f"## {title}\n{body}" for score, title, body in scored[:2] if score > 0]
    return "\n\n".join(hits) if hits else "No matching notes."


# ---- registry -----------------------------------------------------------------
_TOOLS = {"calculator": calculator, "current_time": current_time, "search_docs": search_docs}

TOOL_SPECS = [
    {"type": "function", "function": {
        "name": "calculator",
        "description": "Evaluate an arithmetic expression exactly, e.g. '(1200 * 0.18) / 12'.",
        "parameters": {"type": "object", "properties": {"expression": {"type": "string"}},
                       "required": ["expression"]}}},
    {"type": "function", "function": {
        "name": "current_time",
        "description": "The current date and time in an IANA time zone such as 'Asia/Kolkata' or 'UTC'.",
        "parameters": {"type": "object", "properties": {"timezone": {"type": "string"}},
                       "required": ["timezone"]}}},
    {"type": "function", "function": {
        "name": "search_docs",
        "description": "Search the notes about llmtrace, agent observability and this chatbot.",
        "parameters": {"type": "object", "properties": {"query": {"type": "string"}},
                       "required": ["query"]}}},
]


def run_tool(name: str, arguments: str) -> str:
    """Run one tool call from the model. Failures go back to the model as text, never raised."""
    try:
        with llmtrace.span(name, type="tool") as s:
            args = json.loads(arguments or "{}")
            if not isinstance(args, dict):
                raise ValueError("tool arguments must be a JSON object")
            s.set_input(args)
            fn = _TOOLS.get(name)
            if fn is None:
                raise LookupError(f"there is no tool called {name!r}")
            result = fn(**args)
            s.set_output(result)
            return result
    except Exception as e:
        return f"Error: {type(e).__name__}: {e}"
