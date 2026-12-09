"""Process-wide tracing configuration. None means tracing is off and every hook is a pass-through."""
from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Callable, Optional


@dataclass
class State:
    project: str
    capture_content: bool
    max_field_chars: int
    mask: Optional[Callable[[Any], Any]] = None
    prices: Any = None  # llmtrace.cost.PriceTable
    static_attributes: dict = field(default_factory=dict)
    exporter: Any = None  # llmtrace.exporter.BackgroundExporter


_current: Optional[State] = None


def get() -> Optional[State]:
    return _current


def set(state: Optional[State]) -> None:  # noqa: A001 - module-level setter
    global _current
    _current = state
