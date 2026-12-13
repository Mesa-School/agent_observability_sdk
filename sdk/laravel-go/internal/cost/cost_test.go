package cost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/jsonvalue"
)

const solPrices = `{"version": "test-1", "models": [{
	"id": "gpt-6.2-sol", "provider": "openai",
	"match": "^gpt-6\\.2-sol(-\\d{4}-\\d{2}-\\d{2})?$",
	"effective_from": "2026-01-01",
	"usd_per_million": {"input": 2.00, "cache_read": 0.10, "output": 10.00},
	"service_tiers": {"batch": {"input": 1.00, "cache_read": 0.05, "output": 5.00}}
}]}`

var callTime = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

func prices(t *testing.T, data string) *PriceTable {
	t.Helper()
	table, err := ParsePrices([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return table
}

func jsonValue(t *testing.T, data string) any {
	t.Helper()
	return jsonvalue.Plain(json.RawMessage(data))
}

func assertTokens(t *testing.T, kind UsageKind, raw string, want Usage) {
	t.Helper()
	got, ok := Normalize(kind, jsonValue(t, raw))
	if !ok {
		t.Fatalf("Normalize(%q) found no usage", kind)
	}
	got.CacheWriteByTTL = nil
	if got.InputTokens != want.InputTokens || got.CacheReadTokens != want.CacheReadTokens ||
		got.CacheWriteTokens != want.CacheWriteTokens || got.OutputTokens != want.OutputTokens ||
		got.ReasoningTokens != want.ReasoningTokens {
		t.Errorf("Normalize(%q) = %+v, want %+v", kind, got, want)
	}
}

func assertCost(t *testing.T, table *PriceTable, model string, u Usage, at time.Time, tier, want string) {
	t.Helper()
	got, ok := table.Cost(model, u, at, tier)
	if want == "" {
		if ok {
			t.Errorf("Cost(%q) = %s, want no price", model, got)
		}
		return
	}
	if !ok || !got.Equal(decimal.RequireFromString(want)) {
		t.Errorf("Cost(%q) = %s, %v, want %s", model, got, ok, want)
	}
}

func TestOpenAIChatCachedTokensAreSplitOutOfPromptTokens(t *testing.T) {
	assertTokens(t, UsageOpenAIChat, `{"prompt_tokens": 60000, "completion_tokens": 2000,
		"prompt_tokens_details": {"cached_tokens": 50000},
		"completion_tokens_details": {"reasoning_tokens": 300}}`,
		Usage{InputTokens: 10000, CacheReadTokens: 50000, OutputTokens: 2000, ReasoningTokens: 300})
}

func TestOpenAIResponsesCachedTokensAreSplitOutOfInputTokens(t *testing.T) {
	assertTokens(t, UsageOpenAIResponses, `{"input_tokens": 60000, "output_tokens": 2000,
		"input_tokens_details": {"cached_tokens": 50000, "cache_write_tokens": 0},
		"output_tokens_details": {"reasoning_tokens": 300}}`,
		Usage{InputTokens: 10000, CacheReadTokens: 50000, OutputTokens: 2000, ReasoningTokens: 300})
}

func TestAnthropicInputTokensAlreadyExcludeTheCache(t *testing.T) {
	raw := `{"input_tokens": 10000, "cache_read_input_tokens": 50000, "cache_creation_input_tokens": 3000,
		"cache_creation": {"ephemeral_5m_input_tokens": 2000, "ephemeral_1h_input_tokens": 1000},
		"output_tokens": 2000, "output_tokens_details": {"thinking_tokens": 400}}`
	assertTokens(t, UsageAnthropic, raw, Usage{InputTokens: 10000, CacheReadTokens: 50000,
		CacheWriteTokens: 3000, OutputTokens: 2000, ReasoningTokens: 400})
	u, _ := Normalize(UsageAnthropic, jsonValue(t, raw))
	if u.CacheWriteByTTL["5m"] != 2000 || u.CacheWriteByTTL["1h"] != 1000 {
		t.Errorf("cache writes by TTL = %v", u.CacheWriteByTTL)
	}
}

func TestGeminiThinkingTokensAreBilledAsOutput(t *testing.T) {
	want := Usage{InputTokens: 600, CacheReadTokens: 400, OutputTokens: 70, ReasoningTokens: 20}
	assertTokens(t, UsageGemini, `{"promptTokenCount": 1000, "cachedContentTokenCount": 400,
		"candidatesTokenCount": 50, "thoughtsTokenCount": 20}`, want)
	assertTokens(t, UsageGemini, `{"prompt_token_count": 1000, "cached_content_token_count": 400,
		"candidates_token_count": 50, "thoughts_token_count": 20}`, want)
}

func TestGenericUsageUsesTheStoredColumnNames(t *testing.T) {
	assertTokens(t, UsageGeneric, `{"input_tokens": 1000, "cache_read_tokens": 200, "output_tokens": 50,
		"reasoning_tokens": 10}`,
		Usage{InputTokens: 1000, CacheReadTokens: 200, OutputTokens: 50, ReasoningTokens: 10})
}

func TestMissingOrUnknownUsageIsNotGuessed(t *testing.T) {
	if _, ok := Normalize(UsageOpenAIChat, nil); ok {
		t.Error("nil usage was accepted")
	}
	if _, ok := Normalize("mystery", jsonValue(t, `{"tokens": 5}`)); ok {
		t.Error("an unknown usage kind was accepted")
	}
}

func TestReportedCost(t *testing.T) {
	for raw, want := range map[string]string{
		`{"cost": 0.05}`: "0.05",
		`{"cost": 0.0002, "is_byok": true, "cost_details": {"upstream_inference_cost": 0.001}}`:  "0.0012",
		`{"cost": 0.0002, "is_byok": false, "cost_details": {"upstream_inference_cost": 0.001}}`: "0.0002",
		`{"cost": true}`:       "",
		`{"prompt_tokens": 3}`: "",
	} {
		got, ok := Reported(jsonValue(t, raw))
		if ok != (want != "") || (ok && !got.Equal(decimal.RequireFromString(want))) {
			t.Errorf("Reported(%s) = %s, %v, want %q", raw, got, ok, want)
		}
	}
}

func TestTheWorkedExampleCostsFourAndAHalfCents(t *testing.T) {
	u := Usage{InputTokens: 10000, CacheReadTokens: 50000, OutputTokens: 2000}
	assertCost(t, prices(t, solPrices), "gpt-6.2-sol", u, callTime, "", "0.045")
}

func TestProviderPrefixesAndDatedSnapshotsGetTheSamePrice(t *testing.T) {
	// No "match" here, so this exercises the built-in id matching.
	table := prices(t, `{"models": [{"id": "gpt-6.2-sol", "usd_per_million": {"input": 2}},
		{"id": "claude-x", "usd_per_million": {"input": 3}}]}`)
	u := Usage{InputTokens: 1_000_000}
	for model, want := range map[string]string{
		"openai/gpt-6.2-sol-2026-11-01": "2",
		"GPT-6.2-sol-latest":            "2",
		"us.anthropic.claude-x-v1:0":    "3",
		"claude-x@20261101":             "3",
		"claude-x-20261101":             "3",
		"gpt-6.2-sol-mini":              "",
		"mystery-model":                 "",
	} {
		assertCost(t, table, model, u, callTime, "", want)
	}
}

func TestThePriceInEffectAtCallTimeIsUsed(t *testing.T) {
	table := prices(t, `{"models": [
		{"id": "m", "effective_from": "2026-01-01", "usd_per_million": {"input": 1}},
		{"id": "m", "effective_from": "2027-01-01", "usd_per_million": {"input": 2}}]}`)
	u := Usage{InputTokens: 1_000_000}
	for year, want := range map[int]string{2025: "", 2026: "1", 2027: "2"} {
		assertCost(t, table, "m", u, time.Date(year, 6, 1, 0, 0, 0, 0, time.UTC), "", want)
	}
}

func TestLongContextTierAppliesAboveItsThreshold(t *testing.T) {
	table := prices(t, `{"models": [{"id": "m", "usd_per_million": {"input": 1, "output": 2},
		"tiers": [{"above_input_tokens": 200000, "usd_per_million": {"input": 2}}]}]}`)
	assertCost(t, table, "m", Usage{InputTokens: 200_000}, callTime, "", "0.2")
	// Output keeps the base price, because the tier only overrides input.
	assertCost(t, table, "m", Usage{InputTokens: 250_000, OutputTokens: 1_000_000}, callTime, "", "2.5")
}

func TestAServiceTierUsesItsOwnPrices(t *testing.T) {
	table := prices(t, solPrices)
	u := Usage{InputTokens: 1_000_000}
	assertCost(t, table, "gpt-6.2-sol", u, callTime, "batch", "1")
	assertCost(t, table, "gpt-6.2-sol", u, callTime, "default", "2")
}

func TestCacheWritesArePricedPerTTL(t *testing.T) {
	table := prices(t, `{"models": [{"id": "claude-x", "usd_per_million": {"input": 1, "output": 5,
		"cache_read": 0.1, "cache_write_5m": 1.25, "cache_write_1h": 2}}]}`)
	assertCost(t, table, "claude-x", Usage{CacheWriteTokens: 3_000_000,
		CacheWriteByTTL: map[string]int64{"5m": 2_000_000, "1h": 1_000_000}}, callTime, "", "4.5")
}

func TestMissingCachePricesFallBackToTheInputPrice(t *testing.T) {
	table := prices(t, `{"models": [{"id": "m", "usd_per_million": {"input": 3, "output": 6}}]}`)
	assertCost(t, table, "m", Usage{CacheReadTokens: 1_000_000, CacheWriteTokens: 1_000_000}, callTime, "", "6")
}

func TestALiteLLMPriceFileCanBeLoaded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "litellm.json")
	data := `{"sample_spec": {"input_cost_per_token": 0},
		"openai/gpt-x": {"input_cost_per_token": 2e-06, "output_cost_per_token": 1e-05,
			"cache_read_input_token_cost": 1e-07, "litellm_provider": "openai", "mode": "chat"}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	table, err := LoadPrices(path)
	if err != nil {
		t.Fatal(err)
	}
	u := Usage{InputTokens: 1_000_000, CacheReadTokens: 1_000_000, OutputTokens: 1_000_000}
	assertCost(t, table, "gpt-x", u, callTime, "", "12.1")
	if table.Version != "litellm" {
		t.Errorf("version = %q", table.Version)
	}
}

func TestTheBundledPricesLoad(t *testing.T) {
	assertCost(t, DefaultPrices(), "gpt-6.2-sol", Usage{InputTokens: 1_000_000}, callTime, "", "2")
}

func TestTheBundledPricesMatchThePythonSDK(t *testing.T) {
	python, err := os.ReadFile("../../../python/src/llmtrace/cost/prices.json")
	if os.IsNotExist(err) {
		t.Skip("the Python SDK isn't next to this one")
	} else if err != nil {
		t.Fatal(err)
	}
	lines := func(file []byte) string { return strings.ReplaceAll(string(file), "\r\n", "\n") } // Git may change line endings on Windows
	if lines(python) != lines(bundledPrices) {
		t.Error("prices.json differs from the Python SDK's: copy the newer file over the other")
	}
}

func TestABadPriceTableIsRejectedWithTheModelThatBrokeIt(t *testing.T) {
	for name, data := range map[string]string{
		"not json":   `{`,
		"bad regexp": `{"models": [{"id": "m", "match": "(", "usd_per_million": {"input": 1}}]}`,
		"bad date":   `{"models": [{"id": "m", "effective_from": "soon", "usd_per_million": {"input": 1}}]}`,
	} {
		if _, err := ParsePrices([]byte(data)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
