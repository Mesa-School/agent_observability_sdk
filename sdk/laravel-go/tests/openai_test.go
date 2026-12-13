package tests

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/responses"
	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	"go.mongodb.org/mongo-driver/v2/bson"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

const (
	chatUsage = `{"prompt_tokens":60000,"completion_tokens":2000,"total_tokens":62000,"prompt_tokens_details":{"cached_tokens":50000}}`
	chatBody  = `{"id":"c1","object":"chat.completion","created":1765000000,"model":"gpt-6.2-sol-2026-11-01",
		"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"Hello!"}}],"usage":` + chatUsage + `}`
)

var chatStream = []string{
	chatChunk(`{"role":"assistant","content":""}`, "null"), chatChunk(`{"content":"Hel"}`, "null"),
	chatChunk(`{"content":"lo!"}`, "null"), chatChunk(`{}`, `"stop"`),
	`{"id":"c1","object":"chat.completion.chunk","model":"gpt-6.2-sol-2026-11-01","choices":[],"usage":` + chatUsage + `}`, "[DONE]",
}

func chatChunk(delta, finish string) string {
	return `{"id":"c1","object":"chat.completion.chunk","model":"gpt-6.2-sol-2026-11-01","usage":null,"choices":[{"index":0,"delta":` +
		delta + `,"finish_reason":` + finish + `}]}`
}

// standIn starts an HTTPS server that stands in for every LLM provider, and
// returns a client that sends all requests to it, whatever their host.
func standIn(t *testing.T, handler http.HandlerFunc) *http.Client {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport}
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func stream(events ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		for _, event := range events {
			io.WriteString(w, "data: "+event+"\n\n")
			w.(http.Flusher).Flush()
		}
	}
}

func openAI(t *testing.T, handler http.HandlerFunc, with ...option.RequestOption) *openai.Client {
	t.Helper()
	client := openai.NewClient(append([]option.RequestOption{option.WithAPIKey("test"), option.WithMaxRetries(0),
		option.WithBaseURL("https://llm.test/v1"), option.WithHTTPClient(standIn(t, handler)),
		option.WithMiddleware(llmtrace.Middleware)}, with...)...)
	return &client
}

func chatParams() openai.ChatCompletionNewParams {
	return openai.ChatCompletionNewParams{Model: "gpt-6.2-sol", Temperature: openai.Float(0.2),
		Messages: []openai.ChatCompletionMessageParamUnion{openai.UserMessage("Say hello")}}
}

func capturing(c *llmtrace.Config) { c.CaptureContent = true }

// onlySpan flushes and returns the single span that was stored.
func onlySpan(t *testing.T, ctx context.Context, store *spantest.Store) bson.D {
	t.Helper()
	by := spans(t, ctx, store)
	if len(by) != 1 {
		t.Fatalf("%d spans were recorded, want 1: %v", len(by), by)
	}
	for _, doc := range by {
		return doc
	}
	return nil
}

func TestAChatCallReturnsTheOriginalResponseAndRecordsAnLLMSpan(t *testing.T) {
	client, store := newApp(t)
	got, err := openAI(t, reply(200, chatBody)).Chat.Completions.New(client.Context(), chatParams())
	if err != nil || got.Choices[0].Message.Content != "Hello!" || got.Usage.PromptTokens != 60000 {
		t.Fatalf("the client returned %+v, %v", got, err)
	}
	doc := onlySpan(t, client.Context(), store)
	spantest.AssertField(t, doc, "name", "chat gpt-6.2-sol")
	spantest.AssertField(t, doc, "type", "llm")
	spantest.AssertField(t, doc, "status", "ok")
	spantest.AssertField(t, doc, "provider", "llm.test")
	spantest.AssertField(t, doc, "model", "gpt-6.2-sol-2026-11-01")
	spantest.AssertField(t, doc, "input_tokens", int64(10000))
	spantest.AssertField(t, doc, "cache_read_tokens", int64(50000))
	spantest.AssertField(t, doc, "cost_usd", spantest.Decimal128(t, "0.045"))
	attributes := spantest.Field(t, doc, "attributes").(bson.D)
	spantest.AssertField(t, attributes, "finish_reason", "stop")
	spantest.AssertField(t, attributes, "request_model", "gpt-6.2-sol")
	spantest.AssertField(t, attributes, "params", bson.D{{Key: "temperature", Value: 0.2}})
	spantest.AssertNoField(t, attributes, "retry_count", "stream_incomplete")
	spantest.AssertNoField(t, doc, "input", "output") // content capture is off by default
	if text := mustJSON(t, doc); strings.Contains(text, "Say hello") || strings.Contains(text, "Hello!") {
		t.Errorf("the span holds content: %s", text)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := bson.MarshalExtJSON(v, false, false)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMessagesAndReplyAreCapturedWhenEnabled(t *testing.T) {
	client, store := newApp(t, capturing)
	openAI(t, reply(200, chatBody)).Chat.Completions.New(client.Context(), chatParams())
	doc := onlySpan(t, client.Context(), store)
	spantest.AssertField(t, doc, "input", bson.A{bson.D{{Key: "content", Value: "Say hello"}, {Key: "role", Value: "user"}}})
	spantest.AssertField(t, doc, "output", bson.D{{Key: "content", Value: "Hello!"}, {Key: "role", Value: "assistant"}})
}

func TestStreamedChunksArriveAsTheyAreSentAndTheSpanGetsTextTTFTAndUsage(t *testing.T) {
	client, store := newApp(t, capturing)
	received := make(chan struct{})
	llm := openAI(t, func(w http.ResponseWriter, r *http.Request) {
		stream(chatStream[:2]...)(w, r)
		select { // the rest is only sent once the client has seen the first text
		case <-received:
		case <-time.After(5 * time.Second):
			t.Error("the middleware held back a chunk")
		}
		stream(chatStream[2:]...)(w, r)
	})
	reply, text, chunks := llm.Chat.Completions.NewStreaming(client.Context(), chatParams()), "", 0
	for reply.Next() {
		chunks++
		for _, choice := range reply.Current().Choices {
			if text += choice.Delta.Content; text == "Hel" {
				close(received)
			}
		}
	}
	if reply.Err() != nil || text != "Hello!" || chunks != 5 {
		t.Fatalf("the client read %q in %d chunks: %v", text, chunks, reply.Err())
	}
	doc := onlySpan(t, client.Context(), store)
	spantest.AssertField(t, doc, "output", bson.D{{Key: "content", Value: "Hello!"}, {Key: "role", Value: "assistant"}})
	spantest.AssertField(t, doc, "model", "gpt-6.2-sol-2026-11-01")
	spantest.AssertField(t, doc, "cost_usd", spantest.Decimal128(t, "0.045"))
	spantest.AssertField(t, spantest.Field(t, doc, "attributes").(bson.D), "finish_reason", "stop")
	spantest.AssertNoField(t, spantest.Field(t, doc, "attributes").(bson.D), "stream_incomplete")
	first, start, end := spantest.Field(t, doc, "first_token_at").(time.Time), spantest.Field(t, doc, "start_time").(time.Time), spantest.Field(t, doc, "end_time").(time.Time)
	if !first.After(start) || !first.Before(end) {
		t.Errorf("first token at %s, between %s and %s?", first, start, end)
	}
}

func TestStreamedToolCallsAreReassembled(t *testing.T) {
	client, store := newApp(t, capturing)
	s := openAI(t, stream(
		chatChunk(`{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"search","arguments":"{\"q\":"}}]}`, "null"),
		chatChunk(`{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]}`, "null"),
		chatChunk(`{}`, `"tool_calls"`), "[DONE]")).Chat.Completions.NewStreaming(client.Context(), chatParams())
	for s.Next() {
	}
	doc := onlySpan(t, client.Context(), store)
	spantest.Field(t, doc, "first_token_at")
	spantest.AssertField(t, spantest.Field(t, doc, "output").(bson.D), "tool_calls", bson.A{bson.D{
		{Key: "arguments", Value: `{"q":"x"}`}, {Key: "id", Value: "call_1"}, {Key: "name", Value: "search"}}})
}

func TestAnAbandonedStreamIsStillRecorded(t *testing.T) {
	client, store := newApp(t)
	s := openAI(t, stream(chatStream...)).Chat.Completions.NewStreaming(client.Context(), chatParams())
	s.Next()
	s.Close()
	doc := onlySpan(t, client.Context(), store)
	spantest.AssertField(t, doc, "status", "ok")
	spantest.AssertField(t, spantest.Field(t, doc, "attributes").(bson.D), "stream_incomplete", true)
	spantest.AssertField(t, doc, "cost_source", "no_usage") // usage never arrived: the cost is unknown, not guessed
}

func TestAStreamThatIsNeverClosedIsRecordedWhenItsContextEnds(t *testing.T) {
	client, store := newApp(t)
	ctx, cancel := context.WithCancel(client.Context())
	s := openAI(t, func(w http.ResponseWriter, r *http.Request) {
		stream(chatStream[:2]...)(w, r)
		<-r.Context().Done()
	}).Chat.Completions.NewStreaming(ctx, chatParams())
	s.Next()
	cancel()
	waitFor(t, func() bool { return llmtrace.From(client.Context()).Stats().Emitted == 1 })
	doc := onlySpan(t, client.Context(), store)
	spantest.AssertField(t, doc, "status", "error")
	spantest.AssertField(t, doc, "error", "Canceled")
	s.Close()
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	for range 500 {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}

func TestAnErrorInsideAStreamMarksTheSpan(t *testing.T) {
	client, store := newApp(t)
	s := openAI(t, stream(chatStream[1], `{"error":{"code":"server_error","message":"lost jane@example.com"}}`)).
		Chat.Completions.NewStreaming(client.Context(), chatParams())
	for s.Next() {
	}
	if s.Err() == nil {
		t.Error("the client didn't see the error")
	}
	spantest.AssertField(t, onlySpan(t, client.Context(), store), "error", "APIError (code server_error)")
}

const rateLimited = `{"error":{"message":"Rate limit reached for jane@example.com","type":"requests","code":"rate_limit_exceeded"}}`

func TestAnAPIErrorKeepsItsStatusAndCodeButNotItsMessage(t *testing.T) {
	for _, capture := range []bool{false, true} {
		client, store := newApp(t, func(c *llmtrace.Config) { c.CaptureContent = capture })
		_, err := openAI(t, reply(429, rateLimited)).Chat.Completions.New(client.Context(), chatParams())
		if apiErr, ok := errors.AsType[*openai.Error](err); !ok || apiErr.StatusCode != 429 || apiErr.Code != "rate_limit_exceeded" {
			t.Errorf("the client returned %v", err)
		}
		want := "RateLimitError (status 429, code rate_limit_exceeded)"
		if capture {
			want += ": Rate limit reached for jane@example.com"
		}
		doc := onlySpan(t, client.Context(), store)
		spantest.AssertField(t, doc, "status", "error")
		spantest.AssertField(t, doc, "error", want)
	}
}

func TestAnErrorCodeThatCouldHoldContentIsDropped(t *testing.T) {
	client, store := newApp(t)
	body := `{"error":{"message":"no","code":"no account for jane@example.com"}}`
	openAI(t, reply(400, body)).Chat.Completions.New(client.Context(), chatParams())
	spantest.AssertField(t, onlySpan(t, client.Context(), store), "error", "BadRequestError (status 400)")
}

func TestEachRetryIsASpanOfItsOwn(t *testing.T) {
	client, store := newApp(t)
	attempt := 0
	ctx, root := llmtrace.Start(client.Context(), "root", llmtrace.TypeAgent)
	_, err := openAI(t, func(w http.ResponseWriter, r *http.Request) {
		if attempt++; attempt == 1 {
			w.Header().Set("Retry-After-Ms", "1")
			reply(429, rateLimited)(w, r)
			return
		}
		reply(200, chatBody)(w, r)
	}, option.WithMaxRetries(2)).Chat.Completions.New(ctx, chatParams())
	if err != nil {
		t.Fatal(err)
	}
	root.End(nil)
	if err := llmtrace.From(ctx).Flush(ctx); err != nil {
		t.Fatal(err)
	}
	statuses := map[any]any{}
	for _, doc := range store.Written() {
		doc := doc.(bson.D)
		if spantest.Field(t, doc, "type") == "llm" {
			spantest.AssertField(t, doc, "parent_span_id", root.SpanID())
			var retries any = "none"
			for _, e := range spantest.Field(t, doc, "attributes").(bson.D) {
				if e.Key == "retry_count" {
					retries = e.Value
				}
			}
			statuses[retries] = spantest.Field(t, doc, "status")
		}
	}
	if len(statuses) != 2 || statuses["none"] != "error" || statuses[int64(1)] != "ok" {
		t.Errorf("status by retry = %v", statuses)
	}
}

func TestAFailedConnectionMarksTheSpanAndReturnsTheError(t *testing.T) {
	client, store := newApp(t)
	down := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, spantest.ErrDown
	}}}
	_, err := openAI(t, reply(200, chatBody), option.WithHTTPClient(down)).Chat.Completions.New(client.Context(), chatParams())
	if !errors.Is(err, spantest.ErrDown) {
		t.Errorf("the client returned %v", err)
	}
	spantest.AssertField(t, onlySpan(t, client.Context(), store), "status", "error")
}

func TestUsingTheMiddlewareTwiceRecordsOneSpan(t *testing.T) {
	client, store := newApp(t)
	openAI(t, reply(200, chatBody), option.WithMiddleware(llmtrace.Middleware)).Chat.Completions.New(client.Context(), chatParams())
	onlySpan(t, client.Context(), store)
}

func TestOtherEndpointsAreLeftAlone(t *testing.T) {
	client, store := newApp(t)
	llm := openAI(t, reply(200, `{"object":"list","data":[]}`))
	llm.Models.List(client.Context())
	llm.Embeddings.New(client.Context(), openai.EmbeddingNewParams{Model: "e"})
	if by := spans(t, client.Context(), store); len(by) != 0 {
		t.Errorf("spans = %v", by)
	}
}

func TestAClientWorksUnchangedWhileTracingIsOff(t *testing.T) {
	off := laraveltest.New(t, laravel.Options{}).Context()
	for name, ctx := range map[string]context.Context{"plain context": t.Context(), "no package": off} {
		got, err := openAI(t, reply(200, chatBody)).Chat.Completions.New(ctx, chatParams())
		if err != nil || got.Choices[0].Message.Content != "Hello!" {
			t.Errorf("%s: the client returned %v, %v", name, got, err)
		}
	}
}

func TestTheProviderIsNamedByItsHost(t *testing.T) {
	for url, want := range map[string]string{
		"https://api.openai.com/v1":               "openai",
		"https://openrouter.ai/api/v1":            "openrouter",
		"https://acme.openai.azure.com/openai/v1": "azure_openai",
		"https://openrouter.ai.evil.test/v1":      "openrouter.ai.evil.test",
		"https://llm.internal:8443/v1":            "llm.internal",
	} {
		client, store := newApp(t)
		openAI(t, reply(200, chatBody), option.WithBaseURL(url)).Chat.Completions.New(client.Context(), chatParams())
		spantest.AssertField(t, onlySpan(t, client.Context(), store), "provider", want)
	}
}

func TestOpenRoutersUpstreamProviderAndReportedCostAreStored(t *testing.T) {
	routed := strings.Replace(strings.Replace(chatBody, `{"id"`, `{"provider":"Google","id"`, 1), `{"prompt_tokens"`, `{"cost":0.00042,"prompt_tokens"`, 1)
	client, store := newApp(t)
	openAI(t, reply(200, routed), option.WithBaseURL("https://openrouter.ai/api/v1")).Chat.Completions.New(client.Context(), chatParams())
	doc := onlySpan(t, client.Context(), store)
	spantest.AssertField(t, spantest.Field(t, doc, "attributes").(bson.D), "upstream_provider", "Google")
	spantest.AssertField(t, doc, "cost_source", "reported")
	spantest.AssertField(t, doc, "cost_usd", spantest.Decimal128(t, "0.00042"))
}

func responseReply(status, extra string) string {
	return `{"id":"resp_1","object":"response","created_at":1765000000,"model":"gpt-6.2-sol","status":"` + status + `"` + extra + `,
		"output":[{"type":"message","id":"m1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hi!","annotations":[]}]}],
		"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":5}}}`
}

func compact(t *testing.T, s string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(v)
	return string(data)
}

func TestTheResponsesAPIIsTraced(t *testing.T) {
	params := responses.ResponseNewParams{Model: "gpt-6.2-sol", Instructions: openai.String("Be brief"),
		Input: responses.ResponseNewParamsInputUnion{OfString: openai.String("hi")}}
	check := func(t *testing.T, doc bson.D) {
		t.Helper()
		spantest.AssertField(t, doc, "name", "responses gpt-6.2-sol")
		spantest.AssertField(t, doc, "input_tokens", int64(100))
		spantest.AssertField(t, doc, "output_tokens", int64(20))
		spantest.AssertField(t, doc, "reasoning_tokens", int64(5))
		spantest.AssertField(t, spantest.Field(t, doc, "attributes").(bson.D), "finish_reason", "completed")
		spantest.AssertField(t, doc, "input", bson.D{{Key: "input", Value: "hi"}, {Key: "instructions", Value: "Be brief"}})
		if len(spantest.Field(t, doc, "output").(bson.A)) != 1 {
			t.Errorf("output = %v", spantest.Field(t, doc, "output"))
		}
	}
	t.Run("at once", func(t *testing.T) {
		client, store := newApp(t, capturing)
		if _, err := openAI(t, reply(200, responseReply("completed", ""))).Responses.New(client.Context(), params); err != nil {
			t.Fatal(err)
		}
		check(t, onlySpan(t, client.Context(), store))
	})
	t.Run("streamed", func(t *testing.T) {
		client, store := newApp(t, capturing)
		s := openAI(t, stream(`{"type":"response.output_text.delta","delta":"Hi!","item_id":"m1","output_index":0,"content_index":0}`,
			`{"type":"response.completed","response":`+compact(t, responseReply("completed", ""))+`}`)).Responses.NewStreaming(client.Context(), params)
		for s.Next() {
		}
		doc := onlySpan(t, client.Context(), store)
		check(t, doc)
		spantest.Field(t, doc, "first_token_at")
		spantest.AssertNoField(t, spantest.Field(t, doc, "attributes").(bson.D), "stream_incomplete")
	})
	t.Run("failed", func(t *testing.T) {
		client, store := newApp(t)
		failed := responseReply("failed", `,"error":{"code":"server_error","message":"lost jane@example.com"}`)
		openAI(t, reply(200, failed)).Responses.New(client.Context(), params)
		doc := onlySpan(t, client.Context(), store)
		spantest.AssertField(t, doc, "status", "error")
		spantest.AssertField(t, doc, "error", "APIError (code server_error)")
		spantest.AssertField(t, doc, "input_tokens", int64(100))
	})
}

func TestAReplyThatIsNotWhatWeExpectNeverBreaksTheCaller(t *testing.T) {
	for _, body := range []string{``, `null`, `[]`, `"x"`, `{"choices":"x","usage":[1],"model":5}`, `{"choices":[null]}`, `{"choices":[{"message":null}]`} {
		client, store := newApp(t, capturing)
		openAI(t, reply(200, body)).Chat.Completions.New(client.Context(), chatParams())
		spantest.AssertField(t, onlySpan(t, client.Context(), store), "cost_source", "no_usage")

		client, store = newApp(t, capturing)
		s := openAI(t, stream(body, `{"choices":[{"delta":{"content":["parts"],"tool_calls":"x"}}]}`)).Chat.Completions.NewStreaming(client.Context(), chatParams())
		for s.Next() {
		}
		s.Close()
		onlySpan(t, client.Context(), store)
	}
}
