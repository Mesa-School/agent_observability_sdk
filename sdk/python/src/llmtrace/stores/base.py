"""The contract every database adapter implements.

`write_spans` receives prepared rows (see llmtrace.prepare.COLUMNS) and must be
idempotent on (project_id, span_id): the exporter retries failed batches, so a
batch can arrive twice. `migrate` and `shutdown` are optional.
"""
from __future__ import annotations

from typing import Protocol, Sequence, runtime_checkable


@runtime_checkable
class TraceStore(Protocol):
    def write_spans(self, spans: Sequence[dict]) -> None: ...
