"""Settings from the repo-root .env (or examples/chatbot/.env, or the environment)."""
from __future__ import annotations

import os
from dataclasses import dataclass
from pathlib import Path

from dotenv import load_dotenv

HERE = Path(__file__).resolve().parent
REPO_ROOT = HERE.parents[1]
REQUIRED = ("OPENROUTER_API_KEY", "MONGO_CONNECTION_STRING")


@dataclass(frozen=True)
class Settings:
    openrouter_api_key: str
    openrouter_base_url: str
    model: str
    mongo_url: str
    mongo_database: str
    collection: str
    project: str


def load() -> Settings:
    for path in (HERE / ".env", REPO_ROOT / ".env"):
        if path.exists():
            load_dotenv(path, override=False)
    missing = [k for k in REQUIRED if not os.environ.get(k)]
    if missing:
        raise RuntimeError(f"Set {', '.join(missing)} in {REPO_ROOT / '.env'} (see .env.example)")
    return Settings(
        openrouter_api_key=os.environ["OPENROUTER_API_KEY"],
        openrouter_base_url=os.environ.get("OPENROUTER_BASE_URL") or "https://openrouter.ai/api/v1",
        model=os.environ.get("OPENROUTER_MODEL") or "google/gemini-3.7-flash",
        mongo_url=os.environ["MONGO_CONNECTION_STRING"],
        mongo_database=os.environ.get("MONGO_DATABASE") or "agent_observability",
        collection=os.environ.get("MONGO_COLLECTION") or "llm_spans",
        project=os.environ.get("LLMTRACE_PROJECT") or "chatbot",
    )
