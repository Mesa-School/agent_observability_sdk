package llmtrace

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/provider"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/record"
)

// Middleware records the LLM calls of an OpenAI or Anthropic client: their
// model, tokens, cost, timing and errors, for whole and streamed replies. It
// fits the official SDKs of both:
//
//	openai.NewClient(option.WithMiddleware(llmtrace.Middleware))
//	anthropic.NewClient(option.WithMiddleware(llmtrace.Middleware))
//
// It also covers any service with OpenAI's API, such as OpenRouter, Azure or
// vLLM. Chat completions, responses and messages are recorded, and other
// requests pass through. When the SDK retries a request, each attempt is a span.
//
// Pass the request, or the ctx of a job or command, to each call. A call with
// another context isn't recorded.
func Middleware(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	ctx := req.Context()
	api := provider.APIOf(req)
	if api == nil || ctx.Value(recordedKey{}) != nil {
		return next(req)
	}
	span := newSpan(ctx, api.Label, TypeLLM)
	if span == nil {
		return next(req)
	}
	safely(func() { api.Describe(req, span.active.cfg.CaptureContent, span.update) })

	res, err := next(req.WithContext(context.WithValue(ctx, recordedKey{}, true)))
	if err != nil || res == nil || res.Body == nil {
		span.End(err)
		return res, err
	}
	res.Body = observe(ctx, span, api.NewReply(span.active.cfg.CaptureContent), res)
	return res, nil
}

// recordedKey marks a request that is being recorded, so that a middleware
// given both to a client and to one of its calls doesn't record it twice.
type recordedKey struct{}

// safely runs code that looks at a request or reply. A bug in it must not
// reach the application.
func safely(look func()) {
	defer func() {
		if p := recover(); p != nil {
			slog.Debug("llmtrace: recording an LLM call failed", "panic", p)
		}
	}()
	look()
}

// A replyBody reads along while the application reads a reply, and ends the
// span with it. It passes on every byte as it arrives, and holds back nothing.
type replyBody struct {
	io.ReadCloser
	status int

	mu       sync.Mutex
	span     *Span // nil once it has ended
	reply    provider.Reply
	sse      *provider.SSEParser // nil for a reply that isn't streamed
	buffer   []byte              // what has arrived of one that isn't
	tooBig   bool
	stopWait func() bool
}

func observe(ctx context.Context, span *Span, reply provider.Reply, res *http.Response) *replyBody {
	b := &replyBody{ReadCloser: res.Body, status: res.StatusCode, span: span, reply: reply}
	if res.StatusCode < 400 && strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		b.sse = &provider.SSEParser{}
	}
	// A reply that is neither read to its end nor closed still gets its span,
	// when the request or job it belongs to is over.
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopWait = context.AfterFunc(ctx, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.end(ctx.Err(), false)
	})
	return b
}

func (b *replyBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.span == nil {
		return n, err
	}
	safely(func() { b.see(p[:n]) })
	if err == io.EOF {
		b.end(nil, false)
	} else if err != nil {
		b.end(err, false)
	}
	return n, err
}

func (b *replyBody) Close() error {
	b.mu.Lock()
	b.end(nil, b.sse != nil) // does nothing after a stream's last event
	b.mu.Unlock()
	return b.ReadCloser.Close()
}

func (b *replyBody) see(data []byte) {
	if b.sse == nil {
		if b.tooBig = b.tooBig || len(b.buffer)+len(data) > provider.MaxReplyBytes; b.tooBig {
			b.buffer = nil
			return
		}
		b.buffer = append(b.buffer, data...)
		return
	}
	b.sse.Feed(data, func(event []byte) {
		if b.span == nil {
			return
		}
		token, last := b.reply.Event(event)
		if token {
			b.span.MarkFirstToken()
		}
		// The SDKs stop reading at the last event, without reaching the end.
		if last {
			b.end(nil, false)
		}
	})
}

// end stores what was read and ends the span, once.
func (b *replyBody) end(err error, incomplete bool) {
	if b.span == nil {
		return
	}
	span := b.span
	b.span = nil
	b.stopWait()

	var info *record.Error
	if err != nil {
		info = record.DescribeError(err)
	}
	safely(func() {
		if b.status >= 400 {
			info = provider.HTTPError(b.status, b.buffer, b.reply)
			return
		}
		if b.sse == nil {
			b.reply.Whole(b.buffer)
		}
		span.update(func(r *record.Record) {
			b.reply.Record(r)
			if incomplete {
				r.Set("stream_incomplete", true)
			}
		})
		if failure := b.reply.Failure(); failure != nil {
			info = failure
		}
	})
	b.buffer = nil
	span.finish(info)
}
