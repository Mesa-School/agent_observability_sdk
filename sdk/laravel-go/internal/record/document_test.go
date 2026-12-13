package record

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/cost"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

func testOptions(change ...func(*Options)) *Options {
	cfg := &Options{Project: "p", CaptureContent: true, MaxFieldChars: 20_000, Prices: spantest.Prices()}
	for _, c := range change {
		c(cfg)
	}
	return cfg
}

func testRecord(change ...func(*Record)) *Record {
	r := &Record{TraceID: "t", SpanID: "s", ParentID: "t", Type: TypeLLM, Name: "chat", Status: "ok",
		Start: spantest.CallTime, End: spantest.CallTime.Add(time.Second), Provider: "openai", Model: "gpt-6.2-sol"}
	for _, c := range change {
		c(r)
	}
	return r
}

func TestADocumentUsesTheSpanIDAsItsIDAndLeavesOutEmptyFields(t *testing.T) {
	doc := Document(testRecord(func(r *Record) { r.ParentID = "" }), testOptions())
	spantest.AssertField(t, doc, "_id", "s")
	spantest.AssertField(t, doc, "project_id", "p")
	spantest.AssertField(t, doc, "type", "llm")
	spantest.AssertField(t, doc, "tags", bson.A{})
	spantest.AssertField(t, doc, "attributes", bson.D{})
	// The trace viewer finds root spans by parent_span_id not existing.
	spantest.AssertNoField(t, doc, "span_id", "parent_span_id", "first_token_at", "error", "user_id", "session_id",
		"input", "output", "usage_raw", "cost_usd", "input_tokens")
}

func TestHowLongAStepTookIsStoredToTheMicrosecond(t *testing.T) {
	doc := Document(testRecord(func(r *Record) { r.End = r.Start.Add(12_400 * time.Nanosecond) }), testOptions())
	spantest.AssertField(t, doc, "duration_ms", 0.012)
	doc = Document(testRecord(func(r *Record) { r.End = r.Start.Add(1836*time.Millisecond + 250*time.Microsecond) }), testOptions())
	spantest.AssertField(t, doc, "duration_ms", 1836.25)
}

func TestTokensAndAComputedCostAreStored(t *testing.T) {
	doc := Document(testRecord(func(r *Record) {
		r.Usage, r.UsageKind = json.RawMessage(spantest.OpenAIUsage), cost.UsageOpenAIChat
	}), testOptions())
	spantest.AssertField(t, doc, "input_tokens", int64(10000))
	spantest.AssertField(t, doc, "cache_read_tokens", int64(50000))
	spantest.AssertField(t, doc, "output_tokens", int64(2000))
	spantest.AssertField(t, doc, "cost_usd", spantest.Decimal128(t, "0.045"))
	spantest.AssertField(t, doc, "cost_source", "computed")
	spantest.AssertField(t, doc, "price_table_version", "p1")
}

func TestACostReportedByTheProviderWins(t *testing.T) {
	doc := Document(testRecord(func(r *Record) {
		r.Usage = json.RawMessage(strings.Replace(spantest.OpenAIUsage, "{", `{"cost": 0.05, `, 1))
		r.UsageKind = cost.UsageOpenAIChat
	}), testOptions())
	spantest.AssertField(t, doc, "cost_usd", spantest.Decimal128(t, "0.05"))
	spantest.AssertField(t, doc, "cost_source", "reported")
	spantest.AssertNoField(t, doc, "price_table_version")
}

func TestAnUnknownModelIsMarkedUnpricedNotGuessed(t *testing.T) {
	doc := Document(testRecord(func(r *Record) {
		r.Model, r.Usage, r.UsageKind = "mystery-1", json.RawMessage(spantest.OpenAIUsage), cost.UsageOpenAIChat
	}), testOptions())
	spantest.AssertField(t, doc, "cost_source", "unpriced")
	spantest.AssertField(t, doc, "input_tokens", int64(10000))
	spantest.AssertNoField(t, doc, "cost_usd")
}

func TestOnlyAnLLMSpanWithoutUsageSaysSo(t *testing.T) {
	spantest.AssertField(t, Document(testRecord(), testOptions()), "cost_source", "no_usage")
	tool := Document(testRecord(func(r *Record) { r.Type = "tool" }), testOptions())
	spantest.AssertNoField(t, tool, "cost_source")
}

func TestLargeContentIsTruncatedWithAMarker(t *testing.T) {
	doc := Document(testRecord(func(r *Record) { r.Output = strings.Repeat("é", 5000) }),
		testOptions(func(c *Options) { c.MaxFieldChars = 100 }))
	out := spantest.Field(t, doc, "output").(bson.D)
	spantest.AssertField(t, out, "_truncated", true)
	spantest.AssertField(t, out, "chars", int64(5002)) // characters, not bytes, plus two quotes
	if preview := spantest.Field(t, out, "preview").(string); len([]rune(preview)) != 100 {
		t.Errorf("preview has %d characters", len([]rune(preview)))
	}
}

func TestTheMaskRunsBeforeTruncation(t *testing.T) {
	mask := func(v any) any {
		s, _ := v.(string)
		return strings.ReplaceAll(s, "ann@example.com", "[email]")
	}
	doc := Document(testRecord(func(r *Record) { r.Input, r.Output = "mail ann@example.com", "ok" }),
		testOptions(func(c *Options) { c.Mask, c.MaxFieldChars = mask, 14 }))
	spantest.AssertField(t, doc, "input", "mail [email]")
	spantest.AssertField(t, doc, "output", "ok")
}

func TestAPanickingMaskRedactsOnlyThatField(t *testing.T) {
	mask := func(v any) any {
		if v == "bad" {
			panic("mask crashed")
		}
		return v
	}
	doc := Document(testRecord(func(r *Record) { r.Input, r.Output = "bad", "fine" }),
		testOptions(func(c *Options) { c.Mask = mask }))
	spantest.AssertField(t, doc, "input", "[redacted: mask failed]")
	spantest.AssertField(t, doc, "output", "fine")
}

func TestStaticAttributesAreOverriddenByTheSpans(t *testing.T) {
	doc := Document(testRecord(func(r *Record) {
		r.Attributes = map[string]any{"release": "from-span", "n": int64(2)}
	}), testOptions(func(c *Options) { c.Environment, c.Release = "production", "v1" }))
	spantest.AssertField(t, doc, "attributes", bson.D{
		{Key: "environment", Value: "production"}, {Key: "n", Value: int64(2)}, {Key: "release", Value: "from-span"}})
}

func TestTheErrorMessageIsContent(t *testing.T) {
	r := testRecord(func(r *Record) {
		r.Status = "error"
		r.Err = &Error{Type: "RateLimitError", Status: 429, Code: "rate_limit_exceeded", Message: "for jane@example.com"}
	})
	const short = "RateLimitError (status 429, code rate_limit_exceeded)"
	spantest.AssertField(t, Document(r, testOptions(func(c *Options) { c.CaptureContent = false })), "error", short)
	spantest.AssertField(t, Document(r, testOptions()), "error", short+": for jane@example.com")
	spantest.AssertField(t, Document(r, testOptions(func(c *Options) { c.Mask = func(any) any { return "[masked]" } })),
		"error", short+": [masked]")
	spantest.AssertField(t, Document(r, testOptions(func(c *Options) { c.Mask = func(any) any { panic("bug") } })),
		"error", short+": [redacted: mask failed]")

	r.Err.Message = strings.Repeat("x", 10_000)
	if text := spantest.Field(t, Document(r, testOptions()), "error").(string); len(text) != 2000 {
		t.Errorf("the error has %d characters, want 2000", len(text))
	}
}

func TestValuesMongoDBWouldRejectAreMadeSafe(t *testing.T) {
	deep := strings.Repeat("[", 200) + strings.Repeat("]", 200)
	doc := Document(testRecord(func(r *Record) {
		r.Input = json.RawMessage(`{"a\u0000b": 1, "deep": ` + deep + `}`)
		r.Output = "bad utf8 \xff"
	}), testOptions())
	if _, err := bson.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	spantest.AssertField(t, spantest.Field(t, doc, "input").(bson.D), "ab", int64(1))
	spantest.AssertField(t, doc, "output", "bad utf8 \uFFFD")
}
