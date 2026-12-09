"""Token normalization and pricing.

Providers count cached tokens differently: OpenAI and Gemini include them in
the input count, Anthropic excludes them. normalize_usage() maps every provider
onto the same non-overlapping buckets, and PriceTable prices those buckets with
explicit, dated prices (no global multipliers).
"""
from __future__ import annotations

import datetime as _dt
import json
import re
from dataclasses import dataclass, field
from decimal import Decimal
from importlib import resources
from typing import Optional

_UTC = _dt.timezone.utc
_MILLION = Decimal(1_000_000)


@dataclass
class Usage:
    input_tokens: int = 0          # uncached input only
    cache_read_tokens: int = 0
    cache_write_tokens: int = 0
    output_tokens: int = 0         # billable output, reasoning included
    reasoning_tokens: int = 0      # informational: already inside output_tokens
    cache_write_by_ttl: dict = field(default_factory=dict)


def _n(d: Optional[dict], *path) -> int:
    for key in path:
        if not isinstance(d, dict):
            return 0
        d = d.get(key)
    return int(d or 0)


def _money(v) -> Optional[Decimal]:
    if isinstance(v, bool) or not isinstance(v, (int, float, str, Decimal)):
        return None
    try:
        return Decimal(str(v))
    except ArithmeticError:
        return None


def reported_cost(raw: Optional[dict]) -> Optional[Decimal]:
    """A cost the provider put in the usage block, e.g. OpenRouter's usage.cost.

    With OpenRouter BYOK (your own provider key) `cost` is only OpenRouter's fee and the provider
    bills its own price separately, reported as cost_details.upstream_inference_cost: add both.
    """
    if not isinstance(raw, dict):
        return None
    cost = _money(raw.get("cost"))
    if cost is None:
        return None
    details = raw.get("cost_details")
    if raw.get("is_byok") and isinstance(details, dict):
        cost += _money(details.get("upstream_inference_cost")) or 0
    return cost


def normalize_usage(kind: Optional[str], raw: Optional[dict]) -> Optional[Usage]:
    """Map a provider usage dict to Usage. `kind` is set by the wrapper that captured it."""
    if not isinstance(raw, dict):
        return None
    if kind == "openai.chat":
        cached = _n(raw, "prompt_tokens_details", "cached_tokens")
        # cache_write_tokens is reported separately and is not subtracted from prompt_tokens:
        # check this against your invoice if you are billed for OpenAI cache writes.
        return Usage(input_tokens=max(_n(raw, "prompt_tokens") - cached, 0), cache_read_tokens=cached,
                     cache_write_tokens=_n(raw, "prompt_tokens_details", "cache_write_tokens"),
                     output_tokens=_n(raw, "completion_tokens"),
                     reasoning_tokens=_n(raw, "completion_tokens_details", "reasoning_tokens"))
    if kind == "openai.responses":
        cached = _n(raw, "input_tokens_details", "cached_tokens")
        ttl = {k: _n(raw, "input_tokens_details", "cache_write_tokens_details", f"ttl_{k}_tokens")
               for k in ("30m", "12h")}
        return Usage(input_tokens=max(_n(raw, "input_tokens") - cached, 0), cache_read_tokens=cached,
                     cache_write_tokens=_n(raw, "input_tokens_details", "cache_write_tokens"),
                     output_tokens=_n(raw, "output_tokens"),
                     reasoning_tokens=_n(raw, "output_tokens_details", "reasoning_tokens"),
                     cache_write_by_ttl={k: v for k, v in ttl.items() if v})
    if kind == "anthropic.messages":
        ttl = {"5m": _n(raw, "cache_creation", "ephemeral_5m_input_tokens"),
               "1h": _n(raw, "cache_creation", "ephemeral_1h_input_tokens")}
        return Usage(input_tokens=_n(raw, "input_tokens"),
                     cache_read_tokens=_n(raw, "cache_read_input_tokens"),
                     cache_write_tokens=_n(raw, "cache_creation_input_tokens"),
                     output_tokens=_n(raw, "output_tokens"),
                     reasoning_tokens=_n(raw, "output_tokens_details", "thinking_tokens"),
                     cache_write_by_ttl={k: v for k, v in ttl.items() if v})
    if kind == "generic":  # Usage's own field names, for spans recorded by hand
        return Usage(input_tokens=_n(raw, "input_tokens"), cache_read_tokens=_n(raw, "cache_read_tokens"),
                     cache_write_tokens=_n(raw, "cache_write_tokens"), output_tokens=_n(raw, "output_tokens"),
                     reasoning_tokens=_n(raw, "reasoning_tokens"))
    if kind == "gemini":
        # REST responses use camelCase; the google-genai SDK's usage_metadata dumps to snake_case
        def g(camel: str, snake: str) -> int:
            return _n(raw, camel) or _n(raw, snake)

        cached = g("cachedContentTokenCount", "cached_content_token_count")
        thoughts = g("thoughtsTokenCount", "thoughts_token_count")
        return Usage(input_tokens=max(g("promptTokenCount", "prompt_token_count") - cached, 0),
                     cache_read_tokens=cached,
                     output_tokens=g("candidatesTokenCount", "candidates_token_count") + thoughts,
                     reasoning_tokens=thoughts)
    return None


_VENDOR_PREFIX = re.compile(r"^(?:[a-z]{2,6}\.)?(?:anthropic|meta|amazon|cohere|mistral|ai21|deepseek|openai)\.")


def normalize_model(name: str) -> str:
    """'openai/gpt-x', 'us.anthropic.claude-y-v1:0' and 'models/gemini-z' -> bare model ids."""
    n = name.strip().lower().split("/")[-1]
    n = _VENDOR_PREFIX.sub("", n)
    n = re.sub(r"-v\d+(?::\d+)?$", "", n)
    return re.sub(r":\d+$", "", n)


def _date(value) -> _dt.datetime:
    if not value:
        return _dt.datetime.min.replace(tzinfo=_UTC)
    d = _dt.datetime.fromisoformat(str(value))
    return d if d.tzinfo else d.replace(tzinfo=_UTC)


class PriceTable:
    """Dated prices per model, in USD per million tokens.

    {"version": "...", "models": [{"id": "...", "match": "optional regex",
      "effective_from": "YYYY-MM-DD",
      "usd_per_million": {"input", "output", "cache_read", "cache_write", "cache_write_5m", ...},
      "tiers": [{"above_input_tokens": 200000, "usd_per_million": {...}}],
      "service_tiers": {"batch": {...}}}]}
    """

    def __init__(self, data: dict):
        self.version = str(data.get("version", "unversioned"))
        self._entries = []
        for m in data.get("models", []):
            mid = normalize_model(m["id"])
            self._entries.append({
                **m,
                "_from": _date(m.get("effective_from")),
                "_re": re.compile(m["match"], re.I) if m.get("match") else None,
                "_id_re": re.compile(re.escape(mid) + r"(?:-\d{4}-?\d{2}-?\d{2}|-latest|@\d{8})?"),
                "_tiers": sorted(m.get("tiers", []), key=lambda t: t["above_input_tokens"], reverse=True),
            })
        self._matches: dict = {}

    @classmethod
    def from_file(cls, path: str) -> "PriceTable":
        with open(path, encoding="utf-8") as f:
            data = json.load(f)
        return cls(data) if isinstance(data.get("models"), list) else cls.from_litellm(data)

    @classmethod
    def from_litellm(cls, data: dict, version: Optional[str] = None) -> "PriceTable":
        """Load LiteLLM's model_prices_and_context_window.json (prices per token)."""
        pairs = (("input_cost_per_token", "input"), ("output_cost_per_token", "output"),
                 ("cache_read_input_token_cost", "cache_read"),
                 ("cache_creation_input_token_cost", "cache_write"))
        models = []
        for key, v in data.items():
            if key == "sample_spec" or not isinstance(v, dict):
                continue
            per = {dst: Decimal(str(v[src])) * _MILLION for src, dst in pairs if v.get(src) is not None}
            if per:
                models.append({"id": key, "provider": v.get("litellm_provider"), "usd_per_million": per})
        return cls({"version": version or "litellm", "models": models})

    @classmethod
    def default(cls) -> "PriceTable":
        text = resources.files(__package__).joinpath("prices.json").read_text(encoding="utf-8")
        return cls(json.loads(text))

    def find(self, model: str, at: Optional[_dt.datetime] = None) -> Optional[dict]:
        name = normalize_model(model)
        matches = self._matches.get(name)
        if matches is None:
            matches = [e for e in self._entries
                       if (e["_re"] and e["_re"].fullmatch(name)) or e["_id_re"].fullmatch(name)]
            self._matches[name] = matches
        at = at or _dt.datetime.now(_UTC)
        if at.tzinfo is None:
            at = at.replace(tzinfo=_UTC)
        live = [e for e in matches if e["_from"] <= at]
        return max(live, key=lambda e: e["_from"]) if live else None

    def cost(self, model: Optional[str], usage: Optional[Usage], *, at: Optional[_dt.datetime] = None,
             service_tier: Optional[str] = None) -> Optional[Decimal]:
        if usage is None or not model:
            return None
        entry = self.find(model, at)
        if entry is None:
            return None
        prices = dict(entry["usd_per_million"])
        if service_tier and service_tier in (entry.get("service_tiers") or {}):
            prices = dict(entry["service_tiers"][service_tier])
        total_in = usage.input_tokens + usage.cache_read_tokens + usage.cache_write_tokens
        for tier in entry["_tiers"]:
            if total_in > tier["above_input_tokens"]:
                prices.update(tier["usd_per_million"])
                break

        def price(key: str, fallback: Decimal) -> Decimal:
            return Decimal(str(prices[key])) if key in prices else fallback

        p_in = price("input", Decimal(0))
        total = (p_in * usage.input_tokens
                 + price("cache_read", p_in) * usage.cache_read_tokens
                 + price("output", Decimal(0)) * usage.output_tokens)
        remaining_writes = usage.cache_write_tokens
        for ttl, n in (usage.cache_write_by_ttl or {}).items():
            if n and f"cache_write_{ttl}" in prices:
                total += price(f"cache_write_{ttl}", p_in) * n
                remaining_writes -= n
        total += price("cache_write", p_in) * max(remaining_writes, 0)
        return total / _MILLION


__all__ = ["Usage", "normalize_usage", "normalize_model", "PriceTable"]
