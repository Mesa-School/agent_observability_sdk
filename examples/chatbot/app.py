r"""Chat with a tool-using agent on OpenRouter. Every turn is traced into MongoDB, and the
Traces and Costs pages read those traces back.

    .venv\Scripts\python -m streamlit run app.py
"""
from __future__ import annotations

import datetime as dt
import uuid
from dataclasses import asdict

import altair as alt
import pandas as pd
import streamlit as st

import llmtrace
import runtime
import traces

st.set_page_config(page_title="Agent Observability", page_icon="🧭", layout="wide")

TYPE_COLORS = {"agent": "#6E56CF", "llm": "#0090FF", "tool": "#30A46C"}
ICONS = {"agent": "🤖", "llm": "💬", "tool": "🔧"}
LOCAL_TZ = dt.datetime.now().astimezone().tzinfo


@st.cache_resource(show_spinner="Connecting to MongoDB and OpenRouter…")
def services():
    return runtime.start()  # once per server process: one exporter thread, one Mongo client


def new_session_id() -> str:
    return f"chat-{uuid.uuid4().hex[:8]}"


def money(v) -> str:
    return "–" if v is None else f"${v:,.6f}" if v < 0.01 else f"${v:,.4f}"


def local(t):
    return t.astimezone(LOCAL_TZ) if t is not None else None


# ---- state & sidebar ------------------------------------------------------------
cfg, agent, collection = services()
ss = st.session_state
ss.setdefault("user_id", "demo-user")
ss.setdefault("session_id", new_session_id())
ss.setdefault("messages", [])
ss.setdefault("selected_trace", None)

with st.sidebar:
    st.text_input("User ID", key="user_id", help="Stored on every span of your turns.")
    st.caption(f"Chat session `{ss.session_id}`")
    if st.button("New chat", icon="➕", width="stretch"):
        ss.messages, ss.session_id, ss.selected_trace = [], new_session_id(), None
        st.rerun()
    st.divider()
    st.caption(f"Model **{cfg.model}** via OpenRouter")
    st.caption(f"Traces → MongoDB `{cfg.mongo_database}.{cfg.collection}` (project `{cfg.project}`)")
    with st.expander("Exporter health"):
        st.json(llmtrace.stats())


# ---- chat -----------------------------------------------------------------------
def turn_footer(turn: dict, key: int) -> None:
    tools = ", ".join(turn["tool_calls"]) or "no tools"
    tokens = turn["input_tokens"] + turn["output_tokens"]
    left, right = st.columns([6, 1], vertical_alignment="center")
    left.caption(f"{turn['llm_calls']} LLM calls · {tools} · {tokens:,} tokens · "
                 f"{money(turn['cost_usd'])} · {turn['seconds']:.1f}s")
    if turn["trace_id"] and right.button("Trace →", key=f"trace-{key}", type="tertiary"):
        ss.selected_trace = turn["trace_id"]
        st.switch_page(TRACES)  # no waiting: if the turn is not saved yet, that page says so


def saving_note(refresh_button: bool) -> bool:
    """Say when steps are still on their way to MongoDB, instead of waiting for them."""
    n = llmtrace.stats().get("pending", 0)
    if n:
        left, right = st.columns([4, 1], vertical_alignment="center")
        left.info(f"{n} step{'s' if n != 1 else ''} still being saved in the background, "
                  "usually under a second. Press Refresh to see them.")
        if refresh_button:
            right.button("Refresh", key="refresh-saving", icon="🔄", width="stretch")
    return bool(n)


def chat_page() -> None:
    st.title("💬 Chat with the agent")
    st.caption("The agent can use a calculator, a clock and a small docs search. Every answer is "
               "traced: open **Trace →** under it to see the LLM and tool calls behind it.")
    for i, m in enumerate(ss.messages):
        with st.chat_message(m["role"]):
            st.markdown(m["content"])
            if m.get("turn"):
                turn_footer(m["turn"], i)

    prompt = st.chat_input("Ask something, e.g. “what is 18% of 2,450?” or “does tracing slow my app down?”")
    if not prompt:
        return
    ss.messages.append({"role": "user", "content": prompt})
    with st.chat_message("user"):
        st.markdown(prompt)
    with st.chat_message("assistant"):
        history = [{"role": m["role"], "content": m["content"]} for m in ss.messages]
        try:
            with st.spinner("Thinking…"):
                turn = agent.reply(history, user_id=ss.user_id or "anonymous", session_id=ss.session_id)
        except Exception as e:  # the failed turn is traced too, with status "error"
            ss.messages.pop()
            st.error(f"The agent failed: {type(e).__name__}: {e}\n\nThis failed turn is on the Traces page.")
            return
        st.markdown(turn.answer)
        ss.messages.append({"role": "assistant", "content": turn.answer, "turn": asdict(turn)})
        turn_footer(asdict(turn), len(ss.messages) - 1)


# ---- traces ---------------------------------------------------------------------
def waterfall(spans: list[dict]) -> alt.Chart:
    rows = [{"step": f"{i + 1}. {'   ' * s['depth']}{s['name']}", "type": s["type"],
             "start": s["offset_ms"], "end": s["offset_ms"] + max(s["duration_ms"], 2),
             "duration": f"{s['duration_ms']:.0f} ms", "status": s["status"],
             "cost": money(s["cost_usd"]) if s["cost_usd"] is not None else ""}
            for i, s in enumerate(spans)]
    df = pd.DataFrame(rows)
    return alt.Chart(df).mark_bar(cornerRadius=3, height=16).encode(
        x=alt.X("start:Q", title="milliseconds from the start of the turn"),
        x2="end:Q",
        y=alt.Y("step:N", sort=list(df["step"]), title=None, axis=alt.Axis(labelLimit=320, labelOverlap=False)),
        color=alt.Color("type:N", scale=alt.Scale(domain=list(TYPE_COLORS), range=list(TYPE_COLORS.values())),
                        legend=alt.Legend(orient="top", title=None)),
        tooltip=["step", "type", "duration", "status", "cost"],
    ).properties(height=max(90, 30 * len(df)))


def span_details(s: dict) -> None:
    label = f"{'  ' * s['depth']}{ICONS.get(s['type'], '•')} {s['name']} — {s['duration_ms']:.0f} ms"
    if s["cost_usd"] is not None:
        label += f" · {money(s['cost_usd'])}"
    if s["status"] == "error":
        label += " · ❌ error"
    with st.expander(label):
        facts = {"type": s["type"], "status": s["status"]}
        if s["type"] == "llm":
            facts |= {"model": s["model"], "provider": s["provider"],
                      "routed to": s["attributes"].get("upstream_provider"),
                      "tokens in / cached / out / reasoning":
                          f"{s['input_tokens']} / {s['cache_read_tokens']} / {s['output_tokens']} / "
                          f"{s['reasoning_tokens']}",
                      "cost": f"{money(s['cost_usd'])} ({s['cost_source']})",
                      "finish reason": s["attributes"].get("finish_reason")}
        st.markdown("  \n".join(f"**{k}:** {v}" for k, v in facts.items() if v not in (None, "")))
        if s["error"]:
            st.error(s["error"])
        tabs = st.tabs(["Input", "Output", "Attributes", "Raw usage"])
        for tab, value in zip(tabs, (s["input"], s["output"], s["attributes"], s["usage_raw"])):
            with tab:
                if value is None or value == {}:
                    st.caption("Nothing recorded.")
                elif isinstance(value, str):
                    st.markdown(value)
                else:
                    st.json(value, expanded=2)


def traces_page() -> None:
    st.title("🧭 Traces")
    left, right = st.columns([4, 1], vertical_alignment="bottom")
    scope = left.segmented_control("Show turns from", ["This chat", "This user", "Everyone"],
                                   default="This chat", required=True)
    right.button("Refresh", icon="🔄", width="stretch")
    saving = saving_note(refresh_button=False)
    filters = {"This chat": {"session_id": ss.session_id}, "This user": {"user_id": ss.user_id}}.get(scope, {})
    rows = traces.recent_traces(collection, cfg.project, limit=50, **filters)
    if not rows:
        if not saving:
            st.info("No traces yet. Send a message on the Chat page, or choose **Everyone**.")
        return

    table = pd.DataFrame(rows)
    table["time"] = table["time"].map(local)
    table["tokens"] = table["input_tokens"] + table["output_tokens"]
    event = st.dataframe(
        table[["time", "question", "answer", "status", "llm_calls", "tool_calls", "tokens", "cost_usd",
               "duration_ms", "user_id"]],
        hide_index=True, on_select="rerun", selection_mode="single-row", key="trace_table",
        column_config={
            "time": st.column_config.DatetimeColumn("Time", format="D MMM HH:mm:ss"),
            "question": st.column_config.TextColumn("Question", width="large"),
            "answer": st.column_config.TextColumn("Answer", width="large"),
            "llm_calls": st.column_config.NumberColumn("LLM calls"),
            "tool_calls": st.column_config.NumberColumn("Tools"),
            "cost_usd": st.column_config.NumberColumn("Cost", format="$%.6f"),
            "duration_ms": st.column_config.NumberColumn("Duration", format="%.0f ms"),
            "user_id": "User"})
    ids = [r["trace_id"] for r in rows]
    if event.selection.rows:
        ss.selected_trace = ids[event.selection.rows[0]]
    elif ss.selected_trace not in ids:
        if saving and ss.selected_trace:
            return  # the turn picked with "Trace ->" is still on its way; the note above says so
        ss.selected_trace = ids[0]
    row = rows[ids.index(ss.selected_trace)]
    spans = traces.trace_spans(collection, cfg.project, ss.selected_trace)

    st.subheader(f"“{row['question']}”")
    st.caption(f"trace `{row['trace_id']}` · user `{row['user_id']}` · chat `{row['session_id']}` · "
               f"{local(row['time']):%d %b %Y %H:%M:%S}   (click a row above to inspect another turn)")
    m = st.columns(5)
    m[0].metric("Duration", f"{(row['duration_ms'] or 0) / 1000:.2f} s")
    m[1].metric("LLM calls", row["llm_calls"])
    m[2].metric("Tool calls", row["tool_calls"])
    m[3].metric("Tokens", f"{row['input_tokens'] + row['output_tokens']:,}")
    m[4].metric("Cost", money(row["cost_usd"]))
    # about 150 px go to the legend and the x axis; each step needs its own 34 px row
    st.altair_chart(waterfall(spans), width="stretch", height=150 + 34 * len(spans))
    for s in spans:
        span_details(s)


# ---- costs ----------------------------------------------------------------------
PERIODS = {"Last hour": dt.timedelta(hours=1), "Last 24 hours": dt.timedelta(days=1),
           "Last 7 days": dt.timedelta(days=7), "Last 30 days": dt.timedelta(days=30)}


def costs_page() -> None:
    st.title("💰 Costs and usage")
    period = st.segmented_control("Period", list(PERIODS), default="Last 24 hours", required=True)
    saving_note(refresh_button=True)
    since = dt.datetime.now(dt.timezone.utc) - PERIODS[period]
    o = traces.overview(collection, cfg.project, since)

    a = st.columns(4)
    a[0].metric("Spend", money(o["spend_usd"]))
    a[1].metric("Turns", o["turns"])
    a[2].metric("LLM calls", o["llm_calls"])
    a[3].metric("Tool calls", o["tool_calls"])
    b = st.columns(4)
    b[0].metric("Tokens in / out", f"{o['input_tokens']:,} / {o['output_tokens']:,}")
    b[1].metric("Errors", o["errors"])
    b[2].metric("LLM latency p50", f"{o['llm_p50_ms'] / 1000:.2f} s" if o["llm_p50_ms"] else "–")
    b[3].metric("LLM latency p95", f"{o['llm_p95_ms'] / 1000:.2f} s" if o["llm_p95_ms"] else "–")
    if not o["turns"]:
        st.info("Nothing in this period yet.")
        return

    bucket = "hour" if PERIODS[period] <= dt.timedelta(days=1) else "day"
    series = pd.DataFrame(traces.spend_over_time(collection, cfg.project, since, bucket=bucket))
    st.subheader(f"Spend per {bucket}")
    series["time"] = series["time"].map(local)
    st.bar_chart(series, x="time", y="cost_usd", x_label="", y_label="USD", color=TYPE_COLORS["llm"])

    money_cols = {"key": None, "cost_usd": st.column_config.NumberColumn("Cost", format="$%.6f"),
                  "llm_calls": "LLM calls", "input_tokens": "Tokens in", "output_tokens": "Tokens out"}
    left, right = st.columns(2)
    with left:
        st.subheader("By model")
        by_model = pd.DataFrame(traces.breakdown(collection, cfg.project, since, by="model"))
        st.dataframe(by_model[["key", "llm_calls", "input_tokens", "output_tokens", "cost_usd"]], hide_index=True,
                     column_config={**money_cols, "key": "Model"})
    with right:
        st.subheader("By user")
        by_user = pd.DataFrame(traces.breakdown(collection, cfg.project, since, by="user_id"))
        st.dataframe(by_user[["key", "llm_calls", "tool_calls", "cost_usd"]], hide_index=True,
                     column_config={**money_cols, "key": "User", "tool_calls": "Tool calls"})


CHAT = st.Page(chat_page, title="Chat", icon="💬", default=True)
TRACES = st.Page(traces_page, title="Traces", icon="🧭", url_path="traces")
COSTS = st.Page(costs_page, title="Costs", icon="💰", url_path="costs")
st.navigation([CHAT, TRACES, COSTS]).run()
