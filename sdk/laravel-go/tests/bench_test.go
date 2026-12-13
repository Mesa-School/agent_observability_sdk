package tests

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
)

func benchContext(b *testing.B) context.Context {
	tracer := newTracer(discard{}, func(c *llmtrace.Config) { c.MaxQueue = 1 << 30 })
	return laraveltest.New(b, laravel.Options{Packages: []laravel.Package{tracer}},
		laraveltest.Env(map[string]string{"LLMTRACE_MONGO_URL": "mongodb://unused"})).Context()
}

type discard struct{}

func (discard) Write(context.Context, []any) error { return nil }
func (discard) Close(context.Context) error        { return nil }

// BenchmarkSpan is what one step of an agent costs the request.
func BenchmarkSpan(b *testing.B) {
	ctx := benchContext(b)
	for b.Loop() {
		_, span := llmtrace.Start(ctx, "step", llmtrace.TypeTool)
		span.End(nil)
	}
}

// BenchmarkMiddleware is what recording one LLM call with a 10 KB prompt costs
// the request, next to the seconds the call itself takes.
func BenchmarkMiddleware(b *testing.B) {
	ctx := benchContext(b)
	prompt := `{"model":"gpt-6.2-sol","messages":[{"role":"user","content":"` + strings.Repeat("word ", 2000) + `"}]}`
	for b.Loop() {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.openai.com/v1/chat/completions", strings.NewReader(prompt))
		res, _ := llmtrace.Middleware(req, func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(chatBody))}, nil
		})
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
}
