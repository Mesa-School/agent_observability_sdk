package tests

import (
	"net/http"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"go.mongodb.org/mongo-driver/v2/bson"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

const (
	claudeUsage = `{"input_tokens":10000,"cache_read_input_tokens":50000,"cache_creation_input_tokens":0,"output_tokens":2000,"service_tier":"standard"}`
	claudeReply = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-x","content":[{"type":"text","text":"Hello!"}],
		"stop_reason":"end_turn","stop_sequence":null,"usage":` + claudeUsage + `}`
)

func claudePrices(c *llmtrace.Config) {
	c.CaptureContent = true
	c.Prices, _ = llmtrace.ParsePrices([]byte(`{"version": "t", "models": [{"id": "claude-x", "usd_per_million":
		{"input": 2, "cache_read": 0.1, "output": 10, "cache_write_5m": 2.5}}]}`))
}

func claude(t *testing.T, handler http.HandlerFunc) *anthropic.Client {
	t.Helper()
	client := anthropic.NewClient(option.WithAPIKey("test"), option.WithMaxRetries(0), option.WithBaseURL("https://llm.test"),
		option.WithHTTPClient(standIn(t, handler)), option.WithMiddleware(llmtrace.Middleware))
	return &client
}

func claudeParams() anthropic.MessageNewParams {
	return anthropic.MessageNewParams{Model: "claude-x", MaxTokens: 100,
		System:   []anthropic.TextBlockParam{{Text: "Be brief"}},
		Messages: []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("Say hello"))}}
}

func assertClaudeCall(t *testing.T, doc bson.D) {
	t.Helper()
	spantest.AssertField(t, doc, "provider", "anthropic")
	spantest.AssertField(t, doc, "model", "claude-x")
	spantest.AssertField(t, doc, "name", "chat claude-x")
	spantest.AssertField(t, doc, "input_tokens", int64(10000)) // the cache isn't counted twice
	spantest.AssertField(t, doc, "cache_read_tokens", int64(50000))
	spantest.AssertField(t, doc, "output_tokens", int64(2000))
	spantest.AssertField(t, doc, "cost_usd", spantest.Decimal128(t, "0.045"))
	spantest.AssertField(t, doc, "output", bson.A{bson.D{{Key: "text", Value: "Hello!"}, {Key: "type", Value: "text"}}})
	attributes := spantest.Field(t, doc, "attributes").(bson.D)
	spantest.AssertField(t, attributes, "finish_reason", "end_turn")
	spantest.AssertField(t, attributes, "service_tier", "standard")
	spantest.AssertField(t, spantest.Field(t, attributes, "params").(bson.D), "max_tokens", int64(100))
}

func TestAClaudeCallIsRecorded(t *testing.T) {
	client, store := newApp(t, claudePrices)
	got, err := claude(t, reply(200, claudeReply)).Messages.New(client.Context(), claudeParams())
	if err != nil || got.Content[0].Text != "Hello!" {
		t.Fatalf("the client returned %v, %v", got, err)
	}
	doc := onlySpan(t, client.Context(), store)
	assertClaudeCall(t, doc)
	input := spantest.Field(t, doc, "input").(bson.D)
	spantest.Field(t, input, "system")
	spantest.Field(t, input, "messages")
}

func claudeStream(events ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			name, _, _ := strings.Cut(strings.TrimPrefix(event, `{"type":"`), `"`)
			w.Write([]byte("event: " + name + "\ndata: " + event + "\n\n"))
		}
	}
}

var claudeEvents = []string{
	`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-x","content":[],"stop_reason":null,"usage":` +
		strings.Replace(claudeUsage, `"output_tokens":2000`, `"output_tokens":1`, 1) + `}}`,
	`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
	`{"type":"ping"}`,
	`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hel"}}`,
	`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"lo!"}}`,
	`{"type":"content_block_stop","index":0}`,
	`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":2000,"input_tokens":null}}`,
	`{"type":"message_stop"}`,
}

func TestAClaudeStreamMergesItsFirstAndFinalUsage(t *testing.T) {
	client, store := newApp(t, claudePrices)
	s, events := claude(t, claudeStream(claudeEvents...)).Messages.NewStreaming(client.Context(), claudeParams()), 0
	for s.Next() {
		events++
	}
	if s.Err() != nil || events < len(claudeEvents)-1 { // the SDK may leave out the ping
		t.Fatalf("the client read %d events: %v", events, s.Err())
	}
	doc := onlySpan(t, client.Context(), store)
	assertClaudeCall(t, doc)
	spantest.Field(t, doc, "first_token_at")
	spantest.AssertNoField(t, spantest.Field(t, doc, "attributes").(bson.D), "stream_incomplete")
}

func TestStreamedToolUseAndThinkingAreReassembled(t *testing.T) {
	client, store := newApp(t, claudePrices)
	s := claude(t, claudeStream(claudeEvents[0],
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Hmm"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"abc"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"search","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"q\":"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"x\"}"}}`,
		claudeEvents[6], claudeEvents[7])).Messages.NewStreaming(client.Context(), claudeParams())
	for s.Next() {
	}
	output := spantest.Field(t, onlySpan(t, client.Context(), store), "output").(bson.A)
	spantest.AssertField(t, output[0].(bson.D), "thinking", "Hmm")
	spantest.AssertField(t, output[1].(bson.D), "name", "search")
	spantest.AssertField(t, output[1].(bson.D), "input", bson.D{{Key: "q", Value: "x"}})
}

func TestClaudeCacheWritesArePricedByTTL(t *testing.T) {
	client, store := newApp(t, claudePrices)
	body := strings.Replace(claudeReply, `"cache_creation_input_tokens":0`,
		`"cache_creation_input_tokens":1000000,"cache_creation":{"ephemeral_5m_input_tokens":1000000,"ephemeral_1h_input_tokens":0}`, 1)
	claude(t, reply(200, body)).Messages.New(client.Context(), claudeParams())
	doc := onlySpan(t, client.Context(), store)
	spantest.AssertField(t, doc, "cache_write_tokens", int64(1_000_000))
	spantest.AssertField(t, doc, "cost_usd", spantest.Decimal128(t, "2.545"))
}

func TestAClaudeErrorIsRecordedWithItsType(t *testing.T) {
	const overloaded = `{"type":"error","error":{"type":"overloaded_error","message":"busy with jane@example.com"}}`
	client, store := newApp(t)
	if _, err := claude(t, reply(529, overloaded)).Messages.New(client.Context(), claudeParams()); err == nil {
		t.Error("the client didn't return the error")
	}
	spantest.AssertField(t, onlySpan(t, client.Context(), store), "error", "InternalServerError (status 529, code overloaded_error)")

	client, store = newApp(t)
	s := claude(t, claudeStream(claudeEvents[0], overloaded)).Messages.NewStreaming(client.Context(), claudeParams())
	for s.Next() {
	}
	spantest.AssertField(t, onlySpan(t, client.Context(), store), "error", "APIError (code overloaded_error)")
}
