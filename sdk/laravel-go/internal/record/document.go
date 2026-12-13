package record

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/cost"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/jsonvalue"
)

const (
	maskFailed    = "[redacted: mask failed]"
	maxErrorChars = 2000
)

// Options are the settings that decide what a document holds.
type Options struct {
	Project        string
	Environment    string
	Release        string
	CaptureContent bool
	MaxFieldChars  int
	Mask           func(value any) any
	Prices         *cost.PriceTable
	Server         *Server // nil stores nothing about it
}

// Document turns a record into the document that is stored. Its fields are the
// Python SDK's, duration_ms and metadata, so both can write to one collection.
func Document(r *Record, cfg *Options) bson.D {
	doc := bson.D{{Key: "_id", Value: r.SpanID}, {Key: "project_id", Value: cfg.Project}, {Key: "trace_id", Value: r.TraceID}}
	add := func(name string, value any) { doc = append(doc, bson.E{Key: name, Value: value}) }
	text := func(name, value string) { // leaves out empty fields
		if value != "" {
			add(name, strings.ToValidUTF8(value, "\uFFFD"))
		}
	}

	text("parent_span_id", r.ParentID)
	text("type", r.Type)
	text("name", r.Name)
	add("start_time", r.Start)
	add("end_time", r.End)
	// MongoDB keeps times to the millisecond, and many tools take less than one.
	add("duration_ms", float64(r.End.Sub(r.Start).Round(time.Microsecond).Microseconds())/1000)
	if !r.FirstToken.IsZero() {
		add("first_token_at", r.FirstToken)
	}
	text("status", r.Status)
	if r.Err != nil {
		text("error", errorText(r.Err, cfg))
	}
	text("provider", r.Provider)
	text("model", r.Model)
	usageRaw := jsonvalue.Plain(r.Usage)
	addUsageAndCost(add, r, usageRaw, cfg)
	text("user_id", r.Scope.UserID)
	text("session_id", r.Scope.SessionID)
	tags := bson.A{}
	for _, tag := range r.Scope.Tags {
		tags = append(tags, strings.ToValidUTF8(tag, "\uFFFD"))
	}
	add("tags", tags)
	if m := metadata(&r.Scope, cfg); len(m) > 0 {
		add("metadata", bson.D(m))
	}
	if v := content(r.Input, cfg); v != nil {
		add("input", toBSON(v))
	}
	if v := content(r.Output, cfg); v != nil {
		add("output", toBSON(v))
	}
	if usageRaw != nil {
		add("usage_raw", toBSON(usageRaw))
	}
	attributes := map[string]any{}
	if cfg.Environment != "" {
		attributes["environment"] = cfg.Environment
	}
	if cfg.Release != "" {
		attributes["release"] = cfg.Release
	}
	for _, from := range []map[string]any{r.Scope.Metadata, r.Attributes} {
		for k, v := range from {
			attributes[k] = jsonvalue.Plain(v)
		}
	}
	add("attributes", toBSON(attributes))
	return doc
}

func addUsageAndCost(add func(string, any), r *Record, usageRaw any, cfg *Options) {
	usage, ok := cost.Normalize(r.UsageKind, usageRaw)
	if ok {
		add("input_tokens", usage.InputTokens)
		add("cache_read_tokens", usage.CacheReadTokens)
		add("cache_write_tokens", usage.CacheWriteTokens)
		add("output_tokens", usage.OutputTokens)
		add("reasoning_tokens", usage.ReasoningTokens)
	}
	if price, reported := cost.Reported(usageRaw); reported {
		add("cost_usd", toDecimal128(price))
		add("cost_source", "reported")
		return
	}
	if !ok {
		if r.Type == TypeLLM {
			add("cost_source", "no_usage")
		}
		return
	}
	if cfg.Prices != nil {
		tier, _ := jsonvalue.Plain(r.Attributes["service_tier"]).(string)
		if price, priced := cfg.Prices.Cost(r.Model, usage, r.Start, tier); priced {
			add("cost_usd", toDecimal128(price))
			add("cost_source", "computed")
			add("price_table_version", cfg.Prices.Version)
			return
		}
	}
	add("cost_source", "unpriced")
}

// content masks value and then cuts it short, in that order, so a cut can
// never split personal data in a way the mask no longer recognizes.
func content(value any, cfg *Options) any {
	v := jsonvalue.Plain(value)
	if v == nil {
		return nil
	}
	v = masked(v, cfg)
	data, err := jsonvalue.Marshal(v)
	if err != nil {
		return jsonvalue.Unserializable(v)
	}
	if chars := utf8.RuneCount(data); chars > cfg.MaxFieldChars {
		return map[string]any{
			"_truncated": true, "chars": int64(chars), "preview": firstChars(string(data), cfg.MaxFieldChars),
		}
	}
	return v
}

func masked(v any, cfg *Options) (result any) {
	if cfg.Mask == nil {
		return v
	}
	defer func() {
		if recover() != nil {
			result = maskFailed
		}
	}()
	return jsonvalue.Plain(cfg.Mask(v))
}

func firstChars(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// errorText formats an error as RateLimitError (status 429, code
// rate_limit_exceeded), followed by its message when content is captured.
func errorText(info *Error, cfg *Options) string {
	var details []string
	if info.Status != 0 {
		details = append(details, fmt.Sprintf("status %d", info.Status))
	}
	if info.Code != "" {
		details = append(details, "code "+info.Code)
	}
	text := info.Type
	if len(details) > 0 {
		text += " (" + strings.Join(details, ", ") + ")"
	}
	if cfg.CaptureContent && info.Message != "" {
		message, ok := masked(info.Message, cfg).(string)
		if !ok {
			message = maskFailed
		}
		text += ": " + message
	}
	return firstChars(text, maxErrorChars)
}

// toBSON converts a plain value. Keys are sorted, so equal values are
// stored alike, and lose the null bytes that BSON doesn't allow in them.
func toBSON(v any) any {
	switch v := v.(type) {
	case []any:
		list := make(bson.A, len(v))
		for i := range v {
			list[i] = toBSON(v[i])
		}
		return list
	case map[string]any:
		doc := make(bson.D, 0, len(v))
		for _, k := range slices.Sorted(maps.Keys(v)) {
			doc = append(doc, bson.E{Key: strings.ReplaceAll(k, "\x00", ""), Value: toBSON(v[k])})
		}
		return doc
	}
	return v
}

// toDecimal128 keeps a cost exact, unlike a float.
func toDecimal128(d decimal.Decimal) bson.Decimal128 {
	v, err := bson.ParseDecimal128(d.String())
	if err != nil { // more digits than Decimal128 holds
		v, _ = bson.ParseDecimal128(d.Round(20).String())
	}
	return v
}
