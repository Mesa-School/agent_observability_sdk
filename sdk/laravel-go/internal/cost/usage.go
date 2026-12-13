// Package cost turns the token counts that LLM providers report into one shape,
// and prices them.
package cost

import (
	"strconv"

	"github.com/shopspring/decimal"
)

// Usage counts the tokens of one LLM call in buckets that never overlap.
// Providers disagree on whether cached tokens are part of the input count, so
// every provider's numbers are converted to this shape before pricing.
type Usage struct {
	// InputTokens excludes tokens read from or written to the cache.
	InputTokens      int64 `json:"input_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens,omitzero"`
	CacheWriteTokens int64 `json:"cache_write_tokens,omitzero"`
	// OutputTokens is everything billed as output, reasoning included.
	OutputTokens int64 `json:"output_tokens"`
	// ReasoningTokens is informational: OutputTokens already contains it.
	ReasoningTokens int64 `json:"reasoning_tokens,omitzero"`
	// CacheWriteByTTL splits CacheWriteTokens by cache lifetime, such as "5m"
	// and "1h", for providers that price them differently.
	CacheWriteByTTL map[string]int64 `json:"cache_write_by_ttl,omitempty"`
}

// UsageKind names the shape of a provider's usage block.
type UsageKind string

const (
	UsageGeneric         UsageKind = "generic" // the JSON form of [Usage]
	UsageOpenAIChat      UsageKind = "openai.chat"
	UsageOpenAIResponses UsageKind = "openai.responses"
	UsageAnthropic       UsageKind = "anthropic.messages"
	UsageGemini          UsageKind = "gemini"
)

// tokens reads the count at path in a decoded usage block, or 0.
func tokens(raw any, path ...string) int64 {
	for _, key := range path {
		m, _ := raw.(map[string]any)
		raw = m[key]
	}
	switch n := raw.(type) {
	case int64:
		return max(n, 0)
	case float64:
		return max(int64(n), 0)
	}
	return 0
}

// Normalize converts a provider's usage block, reporting false when there
// is none or its shape isn't known.
func Normalize(kind UsageKind, raw any) (Usage, bool) {
	if _, ok := raw.(map[string]any); !ok {
		return Usage{}, false
	}
	n := func(path ...string) int64 { return tokens(raw, path...) }
	// first reads a count the REST API and the SDKs name differently.
	first := func(names ...string) int64 {
		for _, name := range names {
			if count := n(name); count > 0 {
				return count
			}
		}
		return 0
	}
	switch kind {
	case UsageGeneric:
		return Usage{
			InputTokens:      n("input_tokens"),
			CacheReadTokens:  n("cache_read_tokens"),
			CacheWriteTokens: n("cache_write_tokens"),
			OutputTokens:     n("output_tokens"),
			ReasoningTokens:  n("reasoning_tokens"),
			CacheWriteByTTL: byTTL(map[string]int64{
				"5m": n("cache_write_by_ttl", "5m"), "30m": n("cache_write_by_ttl", "30m"),
				"1h": n("cache_write_by_ttl", "1h"), "12h": n("cache_write_by_ttl", "12h"),
			}),
		}, true
	case UsageOpenAIChat:
		cached := n("prompt_tokens_details", "cached_tokens")
		return Usage{
			// Cache writes are reported separately and aren't subtracted from
			// prompt_tokens: check this against your invoice if OpenAI bills
			// you for cache writes.
			InputTokens:      max(n("prompt_tokens")-cached, 0),
			CacheReadTokens:  cached,
			CacheWriteTokens: n("prompt_tokens_details", "cache_write_tokens"),
			OutputTokens:     n("completion_tokens"),
			ReasoningTokens:  n("completion_tokens_details", "reasoning_tokens"),
		}, true
	case UsageOpenAIResponses:
		cached := n("input_tokens_details", "cached_tokens")
		return Usage{
			InputTokens:      max(n("input_tokens")-cached, 0),
			CacheReadTokens:  cached,
			CacheWriteTokens: n("input_tokens_details", "cache_write_tokens"),
			OutputTokens:     n("output_tokens"),
			ReasoningTokens:  n("output_tokens_details", "reasoning_tokens"),
			CacheWriteByTTL: byTTL(map[string]int64{
				"30m": n("input_tokens_details", "cache_write_tokens_details", "ttl_30m_tokens"),
				"12h": n("input_tokens_details", "cache_write_tokens_details", "ttl_12h_tokens"),
			}),
		}, true
	case UsageAnthropic:
		return Usage{
			InputTokens:      n("input_tokens"),
			CacheReadTokens:  n("cache_read_input_tokens"),
			CacheWriteTokens: n("cache_creation_input_tokens"),
			OutputTokens:     n("output_tokens"),
			ReasoningTokens:  n("output_tokens_details", "thinking_tokens"),
			CacheWriteByTTL: byTTL(map[string]int64{
				"5m": n("cache_creation", "ephemeral_5m_input_tokens"),
				"1h": n("cache_creation", "ephemeral_1h_input_tokens"),
			}),
		}, true
	case UsageGemini:
		cached := first("cachedContentTokenCount", "cached_content_token_count")
		thoughts := first("thoughtsTokenCount", "thoughts_token_count")
		return Usage{
			InputTokens:     max(first("promptTokenCount", "prompt_token_count")-cached, 0),
			CacheReadTokens: cached,
			OutputTokens:    first("candidatesTokenCount", "candidates_token_count") + thoughts,
			ReasoningTokens: thoughts,
		}, true
	}
	return Usage{}, false
}

func byTTL(counts map[string]int64) map[string]int64 {
	for ttl, n := range counts {
		if n == 0 {
			delete(counts, ttl)
		}
	}
	if len(counts) == 0 {
		return nil
	}
	return counts
}

// Reported returns the cost a provider put in its usage block, such as
// OpenRouter's usage.cost. When OpenRouter calls a provider with your own key
// (BYOK), cost is only its fee and the provider bills the rest separately, so
// the two are added.
func Reported(raw any) (decimal.Decimal, bool) {
	usage, _ := raw.(map[string]any)
	cost, ok := money(usage["cost"])
	if !ok {
		return decimal.Zero, false
	}
	if byok, _ := usage["is_byok"].(bool); byok {
		details, _ := usage["cost_details"].(map[string]any)
		if upstream, ok := money(details["upstream_inference_cost"]); ok {
			cost = cost.Add(upstream)
		}
	}
	return cost, true
}

// money reads a JSON amount. Floats convert through their shortest decimal
// form, so 0.05 stays exactly 0.05.
func money(v any) (decimal.Decimal, bool) {
	switch v := v.(type) {
	case int64:
		return decimal.NewFromInt(v), true
	case float64:
		d, err := decimal.NewFromString(strconv.FormatFloat(v, 'g', -1, 64))
		return d, err == nil
	case string:
		d, err := decimal.NewFromString(v)
		return d, err == nil
	}
	return decimal.Zero, false
}
