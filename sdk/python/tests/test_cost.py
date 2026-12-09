import datetime as dt
from decimal import Decimal

from llmtrace.cost import PriceTable, Usage, normalize_usage

UTC = dt.timezone.utc

SOL = {"version": "test-1", "models": [{
    "id": "gpt-6.2-sol", "provider": "openai",
    "match": r"^gpt-6\.2-sol(-\d{4}-\d{2}-\d{2})?$",
    "effective_from": "2026-01-01",
    "usd_per_million": {"input": 2.00, "cache_read": 0.10, "output": 10.00},
    "service_tiers": {"batch": {"input": 1.00, "cache_read": 0.05, "output": 5.00}},
}]}


def tokens(u: Usage):
    return (u.input_tokens, u.cache_read_tokens, u.cache_write_tokens, u.output_tokens, u.reasoning_tokens)


# ---- usage normalization -------------------------------------------------

def test_openai_chat_cached_tokens_are_split_out_of_prompt_tokens():
    u = normalize_usage("openai.chat", {
        "prompt_tokens": 60000, "completion_tokens": 2000,
        "prompt_tokens_details": {"cached_tokens": 50000},
        "completion_tokens_details": {"reasoning_tokens": 300}})
    assert tokens(u) == (10000, 50000, 0, 2000, 300)


def test_openai_responses_cached_tokens_are_split_out_of_input_tokens():
    u = normalize_usage("openai.responses", {
        "input_tokens": 60000, "output_tokens": 2000,
        "input_tokens_details": {"cached_tokens": 50000, "cache_write_tokens": 0},
        "output_tokens_details": {"reasoning_tokens": 300}})
    assert tokens(u) == (10000, 50000, 0, 2000, 300)


def test_anthropic_input_tokens_already_exclude_the_cache():
    u = normalize_usage("anthropic.messages", {
        "input_tokens": 10000, "cache_read_input_tokens": 50000,
        "cache_creation_input_tokens": 3000,
        "cache_creation": {"ephemeral_5m_input_tokens": 2000, "ephemeral_1h_input_tokens": 1000},
        "output_tokens": 2000, "output_tokens_details": {"thinking_tokens": 400}})
    assert tokens(u) == (10000, 50000, 3000, 2000, 400)
    assert u.cache_write_by_ttl == {"5m": 2000, "1h": 1000}


def test_gemini_thinking_tokens_are_billed_as_output():
    u = normalize_usage("gemini", {"promptTokenCount": 60000, "cachedContentTokenCount": 50000,
                                   "candidatesTokenCount": 1500, "thoughtsTokenCount": 500})
    assert tokens(u) == (10000, 50000, 0, 2000, 500)


def test_missing_or_unknown_usage_gives_none():
    assert normalize_usage("openai.chat", None) is None
    assert normalize_usage("mystery", {"tokens": 5}) is None


# ---- pricing -------------------------------------------------------------

def test_the_worked_example_costs_four_and_a_half_cents():
    usage = Usage(input_tokens=10000, cache_read_tokens=50000, output_tokens=2000)
    assert PriceTable(SOL).cost("gpt-6.2-sol", usage) == Decimal("0.045")


def test_provider_prefixes_and_dated_snapshots_get_the_same_price():
    t = PriceTable(SOL)
    assert t.cost("openai/gpt-6.2-sol-2026-11-01", Usage(input_tokens=1_000_000)) == Decimal("2")


def test_an_unknown_model_has_no_price():
    assert PriceTable(SOL).cost("mystery-model", Usage(input_tokens=1)) is None


def test_the_price_in_effect_at_call_time_is_used():
    t = PriceTable({"version": "v", "models": [
        {"id": "m", "effective_from": "2026-01-01", "usd_per_million": {"input": 1, "output": 1}},
        {"id": "m", "effective_from": "2027-01-01", "usd_per_million": {"input": 2, "output": 2}}]})
    u = Usage(input_tokens=1_000_000)
    assert t.cost("m", u, at=dt.datetime(2026, 6, 1, tzinfo=UTC)) == 1
    assert t.cost("m", u, at=dt.datetime(2027, 6, 1, tzinfo=UTC)) == 2
    assert t.cost("m", u, at=dt.datetime(2025, 6, 1, tzinfo=UTC)) is None


def test_long_context_tier_applies_above_its_threshold():
    t = PriceTable({"version": "v", "models": [{
        "id": "m", "usd_per_million": {"input": 1, "output": 2},
        "tiers": [{"above_input_tokens": 200_000, "usd_per_million": {"input": 2, "output": 4}}]}]})
    assert t.cost("m", Usage(input_tokens=100_000)) == Decimal("0.1")
    assert t.cost("m", Usage(input_tokens=250_000)) == Decimal("0.5")


def test_a_service_tier_uses_its_own_explicit_prices():
    t = PriceTable(SOL)
    assert t.cost("gpt-6.2-sol", Usage(input_tokens=1_000_000), service_tier="batch") == 1
    assert t.cost("gpt-6.2-sol", Usage(input_tokens=1_000_000), service_tier="default") == 2


def test_anthropic_cache_writes_are_priced_per_ttl():
    t = PriceTable({"version": "v", "models": [{"id": "claude-x", "usd_per_million": {
        "input": 1, "output": 5, "cache_read": 0.1, "cache_write_5m": 1.25, "cache_write_1h": 2}}]})
    u = Usage(cache_write_tokens=3_000_000, cache_write_by_ttl={"5m": 2_000_000, "1h": 1_000_000})
    assert t.cost("claude-x", u) == Decimal("4.5")


def test_missing_cache_prices_fall_back_to_the_input_price():
    t = PriceTable({"version": "v", "models": [{"id": "m", "usd_per_million": {"input": 3, "output": 6}}]})
    assert t.cost("m", Usage(cache_read_tokens=1_000_000, cache_write_tokens=1_000_000)) == 6


def test_litellm_price_file_can_be_loaded():
    t = PriceTable.from_litellm({
        "sample_spec": {"input_cost_per_token": 0},
        "openai/gpt-x": {"input_cost_per_token": 2e-06, "output_cost_per_token": 1e-05,
                         "cache_read_input_token_cost": 1e-07, "litellm_provider": "openai"},
    }, version="litellm-2026-12-01")
    u = Usage(input_tokens=1_000_000, cache_read_tokens=1_000_000, output_tokens=1_000_000)
    assert t.cost("gpt-x", u) == Decimal("12.1")
    assert t.version == "litellm-2026-12-01"


def test_the_bundled_default_table_loads():
    t = PriceTable.default()
    assert t.version
    assert t.cost("gpt-6.2-sol", Usage(input_tokens=1_000_000)) == 2


def test_generic_usage_uses_the_stored_column_names():
    u = normalize_usage("generic", {"input_tokens": 1000, "cache_read_tokens": 200,
                                    "output_tokens": 50, "reasoning_tokens": 10})
    assert tokens(u) == (1000, 200, 0, 50, 10)


def test_gemini_usage_from_the_python_sdk_uses_snake_case_names():
    # google-genai's usage_metadata dumps to snake_case; the REST API returns camelCase
    u = normalize_usage("gemini", {"prompt_token_count": 1000, "cached_content_token_count": 400,
                                   "candidates_token_count": 50, "thoughts_token_count": 20})
    assert tokens(u) == (600, 400, 0, 70, 20)


def test_reported_cost_reads_openrouter_usage():
    from llmtrace.cost import reported_cost
    assert reported_cost({"cost": 0.05}) == Decimal("0.05")
    assert reported_cost({"cost": 0.0002, "is_byok": True,
                          "cost_details": {"upstream_inference_cost": 0.001}}) == Decimal("0.0012")
    assert reported_cost({"cost": True}) is None and reported_cost({"prompt_tokens": 3}) is None
