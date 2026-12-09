"""Wires the pieces together: MongoDB store -> llmtrace -> OpenRouter client -> agent."""
from __future__ import annotations

from openai import OpenAI

import llmtrace
import settings
from agent import Agent
from llmtrace.stores import MongoStore


def start():
    """Returns (settings, agent, spans collection). Call once per process."""
    cfg = settings.load()
    store = MongoStore.from_url(cfg.mongo_url, database=cfg.mongo_database, collection=cfg.collection)
    store.migrate()  # creates the collection and its indexes if they are missing
    llmtrace.init(
        store=store,
        project=cfg.project,
        capture_content=True,  # a demo: store prompts and answers so the trace viewer can show them
        flush_interval_s=0.5,
        environment="local",
    )
    client = llmtrace.wrap(OpenAI(
        base_url=cfg.openrouter_base_url,
        api_key=cfg.openrouter_api_key,
        default_headers={"X-Title": "Agent Observability demo"},  # names the app in OpenRouter's activity log
    ))
    return cfg, Agent(client, cfg.model), store.collection
