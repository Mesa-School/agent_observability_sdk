from decimal import Decimal

from llmtrace._state import State
from llmtrace.cost import PriceTable
from llmtrace.prepare import COLUMNS, prepare_batch

PRICES = PriceTable({"version": "p1", "models": [
    {"id": "gpt-6.2-sol", "usd_per_million": {"input": 2.0, "cache_read": 0.1, "output": 10.0}}]})


def state(**kw):
    defaults = dict(project="p", capture_content=True, max_field_chars=20_000, prices=PRICES)
    return State(**{**defaults, **kw})


def raw(**kw):
    base = {"project_id": "p", "trace_id": "t", "span_id": "s", "parent_span_id": None,
            "type": "llm", "name": "chat", "start_ns": 1_765_000_000_000_000_000,
            "end_ns": 1_765_000_001_000_000_000, "first_token_ns": None, "status": "ok",
            "error": None, "provider": "openai", "model": "gpt-6.2-sol", "input": None,
            "output": None, "usage_raw": None, "usage_kind": None, "user_id": None,
            "session_id": None, "tags": [], "attributes": {}}
    return {**base, **kw}


OPENAI_USAGE = {"prompt_tokens": 60000, "completion_tokens": 2000,
                "prompt_tokens_details": {"cached_tokens": 50000}}


def test_rows_have_exactly_the_store_columns():
    [row] = prepare_batch([raw()], state())
    assert tuple(row) == COLUMNS


def test_llm_span_gets_token_columns_and_a_computed_cost():
    [row] = prepare_batch([raw(usage_raw=OPENAI_USAGE, usage_kind="openai.chat")], state())
    assert (row["input_tokens"], row["cache_read_tokens"], row["output_tokens"]) == (10000, 50000, 2000)
    assert row["cost_usd"] == Decimal("0.045")
    assert (row["cost_source"], row["price_table_version"]) == ("computed", "p1")


def test_a_cost_reported_by_the_provider_wins():
    usage = {**OPENAI_USAGE, "cost": 0.05}
    [row] = prepare_batch([raw(usage_raw=usage, usage_kind="openai.chat")], state())
    assert row["cost_usd"] == Decimal("0.05")
    assert row["cost_source"] == "reported"


def test_an_unknown_model_is_marked_unpriced_not_guessed():
    [row] = prepare_batch([raw(model="mystery-1", usage_raw=OPENAI_USAGE, usage_kind="openai.chat")], state())
    assert row["cost_usd"] is None
    assert row["cost_source"] == "unpriced"
    assert row["input_tokens"] == 10000


def test_an_llm_span_without_usage_says_so():
    [row] = prepare_batch([raw()], state())
    assert row["cost_source"] == "no_usage"


def test_large_content_is_truncated_with_a_marker():
    [row] = prepare_batch([raw(output="x" * 5000)], state(max_field_chars=100))
    out = row["output"]
    assert out["_truncated"] is True and out["chars"] > 5000
    assert len(out["preview"]) == 100


def test_the_mask_runs_on_input_and_output():
    mask = lambda v: "[masked]" if isinstance(v, str) and "@" in v else v
    [row] = prepare_batch([raw(input="ann@example.com", output="ok")], state(mask=mask))
    assert (row["input"], row["output"]) == ("[masked]", "ok")


def test_a_failing_mask_blanks_only_that_field():
    def mask(v):
        if v == "bad":
            raise RuntimeError("mask crashed")
        return v

    [row] = prepare_batch([raw(input="bad", output="fine")], state(mask=mask))
    assert row["input"] == "[redacted: mask failed]"
    assert row["output"] == "fine"


BYOK = {**OPENAI_USAGE, "cost": 0, "is_byok": True,
        "cost_details": {"upstream_inference_cost": 0.0011205}}


def test_openrouter_byok_cost_includes_what_the_upstream_provider_bills():
    # with your own provider key, OpenRouter's `cost` is only its fee; the provider bills the rest
    [row] = prepare_batch([raw(usage_raw=BYOK, usage_kind="openai.chat")], state())
    assert (row["cost_usd"], row["cost_source"]) == (Decimal("0.0011205"), "reported")
