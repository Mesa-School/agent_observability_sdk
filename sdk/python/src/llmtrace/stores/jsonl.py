"""Append-only JSON Lines file: no database needed. Good for local development and tests,
or as a buffer another process ships elsewhere."""
from __future__ import annotations

import json
import threading
from typing import Sequence

from ..prepare import jsonable


class JsonlStore:
    def __init__(self, path: str):
        self.path = path
        self._lock = threading.Lock()

    def write_spans(self, spans: Sequence[dict]) -> None:
        if not spans:
            return
        text = "".join(json.dumps(jsonable(s), ensure_ascii=False) + "\n" for s in spans)
        with self._lock, open(self.path, "a", encoding="utf-8") as f:
            f.write(text)
