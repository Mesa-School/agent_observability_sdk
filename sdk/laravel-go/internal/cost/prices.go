package cost

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
)

//go:embed prices.json
var bundledPrices []byte

// PriceTable holds dated prices per model, in USD per million tokens:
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
type PriceTable struct {
	// Version is stored with each computed cost, so you can tell which prices
	// produced it.
	Version string

	entries []priceEntry
	matches sync.Map // normalized model name -> []*priceEntry
}

type rates map[string]decimal.Decimal

type priceEntry struct {
	ID            string           `json:"id"`
	Match         string           `json:"match"`
	EffectiveFrom string           `json:"effective_from"`
	USDPerMillion rates            `json:"usd_per_million"`
	Tiers         []priceTier      `json:"tiers"`
	ServiceTiers  map[string]rates `json:"service_tiers"`

	from  time.Time
	id    *regexp.Regexp
	match *regexp.Regexp
}

type priceTier struct {
	AboveInputTokens int64 `json:"above_input_tokens"`
	USDPerMillion    rates `json:"usd_per_million"`
}

// DefaultPrices returns the small sample table bundled with llmtrace. Load
// your providers' real prices with [LoadPrices].
func DefaultPrices() *PriceTable {
	table, err := ParsePrices(bundledPrices)
	if err != nil {
		panic(err) // the bundled file is covered by tests
	}
	return table
}

// LoadPrices reads a price table from a JSON file, either in the format
// [PriceTable] describes or LiteLLM's model_prices_and_context_window.json.
func LoadPrices(path string) (*PriceTable, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("llmtrace: reading prices: %w", err)
	}
	return ParsePrices(data)
}

// ParsePrices reads a price table from JSON. See [LoadPrices].
func ParsePrices(data []byte) (*PriceTable, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("llmtrace: parsing prices: %w", err)
	}
	if models, ok := top["models"]; !ok || !strings.HasPrefix(string(models), "[") {
		return parseLiteLLM(top)
	}
	var file struct {
		Version string       `json:"version"`
		Models  []priceEntry `json:"models"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("llmtrace: parsing prices: %w", err)
	}
	return newPriceTable(file.Version, file.Models)
}

// parseLiteLLM reads LiteLLM's table, which prices single tokens.
func parseLiteLLM(top map[string]json.RawMessage) (*PriceTable, error) {
	var entries []priceEntry
	for _, id := range slices.Sorted(maps.Keys(top)) {
		var m struct {
			Input      *decimal.Decimal `json:"input_cost_per_token"`
			Output     *decimal.Decimal `json:"output_cost_per_token"`
			CacheRead  *decimal.Decimal `json:"cache_read_input_token_cost"`
			CacheWrite *decimal.Decimal `json:"cache_creation_input_token_cost"`
		}
		if id == "sample_spec" || json.Unmarshal(top[id], &m) != nil {
			continue
		}
		perMillion := rates{}
		for name, price := range map[string]*decimal.Decimal{
			"input": m.Input, "output": m.Output, "cache_read": m.CacheRead, "cache_write": m.CacheWrite,
		} {
			if price != nil {
				perMillion[name] = price.Shift(6)
			}
		}
		if len(perMillion) > 0 {
			entries = append(entries, priceEntry{ID: id, USDPerMillion: perMillion})
		}
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("llmtrace: parsing prices: no models found")
	}
	return newPriceTable("litellm", entries)
}

func newPriceTable(version string, entries []priceEntry) (*PriceTable, error) {
	for i := range entries {
		e := &entries[i]
		var err error
		if e.EffectiveFrom != "" {
			if e.from, err = time.Parse(time.DateOnly, e.EffectiveFrom); err != nil {
				if e.from, err = time.Parse(time.RFC3339, e.EffectiveFrom); err != nil {
					return nil, fmt.Errorf("llmtrace: prices for %q: effective_from %q is not a date like 2026-12-01", e.ID, e.EffectiveFrom)
				}
			}
		}
		if e.Match != "" {
			if e.match, err = regexp.Compile(`(?i)^(?:` + e.Match + `)$`); err != nil {
				return nil, fmt.Errorf("llmtrace: prices for %q: %w", e.ID, err)
			}
		}
		// A dated snapshot costs the same as the model it is a snapshot of.
		e.id = regexp.MustCompile(`^` + regexp.QuoteMeta(normalizeModel(e.ID)) +
			`(?:-\d{4}-?\d{2}-?\d{2}|-latest|@\d{8})?$`)
		slices.SortFunc(e.Tiers, func(a, b priceTier) int {
			return cmp.Compare(b.AboveInputTokens, a.AboveInputTokens)
		})
	}
	return &PriceTable{Version: cmp.Or(version, "unversioned"), entries: entries}, nil
}

var (
	vendorPrefix = regexp.MustCompile(`^(?:[a-z]{2,6}\.)?(?:anthropic|meta|amazon|cohere|mistral|ai21|deepseek|openai)\.`)
	bedrockRev   = regexp.MustCompile(`-v\d+(?::\d+)?$`)
	revision     = regexp.MustCompile(`:\d+$`)
)

// normalizeModel turns "openai/gpt-x", "us.anthropic.claude-y-v1:0" and
// "models/gemini-z" into bare model ids.
func normalizeModel(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	name = name[strings.LastIndex(name, "/")+1:]
	name = vendorPrefix.ReplaceAllString(name, "")
	name = bedrockRev.ReplaceAllString(name, "")
	return revision.ReplaceAllString(name, "")
}

// find returns the entry for model that was in effect at the given time.
func (t *PriceTable) find(model string, at time.Time) *priceEntry {
	name := normalizeModel(model)
	cached, ok := t.matches.Load(name)
	if !ok {
		var matches []*priceEntry
		for i := range t.entries {
			if e := &t.entries[i]; e.id.MatchString(name) || (e.match != nil && e.match.MatchString(name)) {
				matches = append(matches, e)
			}
		}
		cached, _ = t.matches.LoadOrStore(name, matches)
	}
	var current *priceEntry
	for _, e := range cached.([]*priceEntry) {
		if !e.from.After(at) && (current == nil || e.from.After(current.from)) {
			current = e
		}
	}
	return current
}

// Cost returns what a call cost in USD, or false when the table has no price
// for the model at that time. serviceTier may be empty.
func (t *PriceTable) Cost(model string, u Usage, at time.Time, serviceTier string) (decimal.Decimal, bool) {
	e := t.find(model, at)
	if model == "" || e == nil {
		return decimal.Zero, false
	}
	prices := e.USDPerMillion
	if tier, ok := e.ServiceTiers[serviceTier]; ok {
		prices = tier
	}
	input := u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
	for _, tier := range e.Tiers { // highest threshold first
		if input > tier.AboveInputTokens {
			prices = maps.Clone(prices)
			maps.Copy(prices, tier.USDPerMillion)
			break
		}
	}
	price := func(name string, fallback decimal.Decimal) decimal.Decimal {
		if p, ok := prices[name]; ok {
			return p
		}
		return fallback
	}
	in := price("input", decimal.Zero)
	total := in.Mul(decimal.NewFromInt(u.InputTokens)).
		Add(price("cache_read", in).Mul(decimal.NewFromInt(u.CacheReadTokens))).
		Add(price("output", decimal.Zero).Mul(decimal.NewFromInt(u.OutputTokens)))
	writes := u.CacheWriteTokens
	for ttl, n := range u.CacheWriteByTTL {
		if p, ok := prices["cache_write_"+ttl]; ok {
			total = total.Add(p.Mul(decimal.NewFromInt(n)))
			writes -= n
		}
	}
	total = total.Add(price("cache_write", in).Mul(decimal.NewFromInt(max(writes, 0))))
	return total.Shift(-6), true
}
