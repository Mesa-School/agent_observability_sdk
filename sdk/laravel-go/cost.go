package llmtrace

import "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/cost"

// Usage counts the tokens of one LLM call in buckets that never overlap:
// InputTokens, CacheReadTokens, CacheWriteTokens and OutputTokens.
// ReasoningTokens is informational, because OutputTokens already contains them,
// and CacheWriteByTTL splits CacheWriteTokens by lifetime, such as "5m".
type Usage = cost.Usage

// UsageKind names the shape of a provider's usage block.
type UsageKind = cost.UsageKind

// The usage blocks that [Span.SetProviderUsage] understands.
const (
	UsageGeneric         = cost.UsageGeneric // the JSON form of [Usage]
	UsageOpenAIChat      = cost.UsageOpenAIChat
	UsageOpenAIResponses = cost.UsageOpenAIResponses
	UsageAnthropic       = cost.UsageAnthropic
	UsageGemini          = cost.UsageGemini
)

// PriceTable holds dated prices per model, in USD per million tokens. Its
// Version is stored with each computed cost. Its JSON looks like this:
//
//	{"version": "2026-12", "models": [{
//	  "id": "gpt-6.2-sol", "match": "optional regular expression",
//	  "effective_from": "2026-12-01",
//	  "usd_per_million": {"input": 2, "cache_read": 0.1, "output": 10},
//	  "tiers": [{"above_input_tokens": 200000, "usd_per_million": {"input": 4}}],
//	  "service_tiers": {"batch": {"input": 1, "output": 5}}
//	}]}
//
// Prices may also name cache_write, or cache_write_5m and similar per cache
// lifetime. A missing cache price falls back to the input price.
type PriceTable = cost.PriceTable

// DefaultPrices returns the small sample table bundled with llmtrace. Load
// your providers' real prices with [LoadPrices].
func DefaultPrices() *PriceTable { return cost.DefaultPrices() }

// LoadPrices reads a price table from a JSON file, either in the format
// [PriceTable] describes or LiteLLM's model_prices_and_context_window.json.
func LoadPrices(path string) (*PriceTable, error) { return cost.LoadPrices(path) }

// ParsePrices reads a price table from JSON. See [LoadPrices].
func ParsePrices(data []byte) (*PriceTable, error) { return cost.ParsePrices(data) }
