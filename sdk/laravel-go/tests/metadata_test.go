package tests

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/queue"
	"go.laravel.com/routing"
	"go.laravel.com/web"
	"go.mongodb.org/mongo-driver/v2/bson"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

const pixel = "Mozilla/5.0 (Linux; Android 16; Pixel 10 Build/BP2A) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36"

// phone asks /api/chats/17 the way an Android phone would, and returns the
// spans: "answer", its child "search", and "in job" from a queued job.
func phone(t *testing.T, change ...func(*llmtrace.Config)) map[string]bson.D {
	t.Helper()
	store := &spantest.Store{}
	client := newAppWith(t, store, laravel.Options{Jobs: []any{answerJob{}}, Routes: laravel.Routes{
		API: func(route *routing.Router, _ *config.Config) {
			route.Post("/chats/{id}", func(r *web.Request) *web.Response {
				if _, err := queue.Dispatch(r, answerJob{"hi"}); err != nil {
					return web.Fail(err)
				}
				ctx := llmtrace.With(r, llmtrace.Details{UserID: "u1", Client: map[string]any{"timezone": "Asia/Kolkata"}})
				ctx, answer := llmtrace.Start(ctx, "answer", llmtrace.TypeAgent)
				_, search := llmtrace.Start(ctx, "search", llmtrace.TypeTool)
				search.End(nil)
				answer.End(nil)
				return web.Text("ok")
			})
		},
	}}, change...)
	client.WithIP("103.21.4.87").WithHeader("User-Agent", pixel).WithHeader("Accept-Language", "en-IN,en;q=0.9").
		WithHeader("Referer", "https://www.app.test/reset?token=secret-1").WithHeader("CF-IPCountry", "IN").
		WithCookie("session", "secret-2").WithToken("secret-3").
		PostJSON("/api/chats/17?key=secret-4", map[string]any{"password": "secret-5"}).AssertOK()
	return spans(t, client.Context(), store)
}

func TestEveryStepOfARequestHasItsMetadata(t *testing.T) {
	found := phone(t)
	for _, name := range []string{"answer", "search", "in job"} {
		metadata := spantest.Field(t, found[name], "metadata").(bson.D)
		device := spantest.Field(t, metadata, "device").(bson.D)
		spantest.AssertField(t, device, "type", "mobile")
		spantest.AssertField(t, device, "model", "Pixel 10")
		spantest.AssertField(t, device, "languages", bson.A{"en-IN", "en"})
		spantest.AssertField(t, metadata, "network", bson.D{{Key: "ip", Value: "103.21.4.0"}, {Key: "country", Value: "IN"}})
		request := spantest.Field(t, metadata, "request").(bson.D)
		spantest.AssertField(t, request, "method", "POST")
		spantest.AssertField(t, request, "route", "/api/chats/{id}")
		spantest.AssertField(t, request, "referer", "www.app.test")
		if id := spantest.Field(t, request, "id"); id == "" {
			t.Error("the request has no id")
		}
		server := spantest.Field(t, metadata, "server").(bson.D)
		spantest.AssertField(t, server, "os", runtime.GOOS)
		if v := spantest.Field(t, server, "laravel").(string); !strings.HasPrefix(v, "v") {
			t.Errorf("laravel = %q", v)
		}
	}
	spantest.AssertField(t, spantest.Field(t, found["search"], "metadata").(bson.D), "client", bson.D{{Key: "timezone", Value: "Asia/Kolkata"}})
}

func TestMetadataHoldsNoSecrets(t *testing.T) {
	for name, doc := range phone(t, func(cfg *llmtrace.Config) { cfg.FullIP = true }) {
		if text := fmt.Sprint(doc); strings.Contains(text, "secret") {
			t.Errorf("%s holds a cookie, token, password or URL parameter: %s", name, text)
		}
	}
}

func TestTheFullIPIsStoredWhenAskedFor(t *testing.T) {
	metadata := spantest.Field(t, phone(t, func(cfg *llmtrace.Config) { cfg.FullIP = true })["answer"], "metadata").(bson.D)
	spantest.AssertField(t, spantest.Field(t, metadata, "network").(bson.D), "ip", "103.21.4.87")
}

func TestCollectingMetadataCanBeTurnedOff(t *testing.T) {
	found := phone(t, func(cfg *llmtrace.Config) { cfg.CollectMetadata = false })
	// What the application passes itself is still stored.
	spantest.AssertField(t, found["answer"], "metadata", bson.D{{Key: "client", Value: bson.D{{Key: "timezone", Value: "Asia/Kolkata"}}}})
	spantest.AssertNoField(t, found["in job"], "metadata")
}

func TestWorkOutsideARequestOnlyDescribesTheServer(t *testing.T) {
	client, store := newApp(t)
	_, span := llmtrace.Start(client.Context(), "nightly", llmtrace.TypeSpan)
	span.End(nil)
	metadata := spantest.Field(t, spans(t, client.Context(), store)["nightly"], "metadata").(bson.D)
	if len(metadata) != 1 || metadata[0].Key != "server" {
		t.Errorf("metadata = %v, want only server", metadata)
	}
}

func TestHowMuchOfAnIPIsStored(t *testing.T) {
	for ip, want := range map[string]string{"103.21.4.87": "103.21.4.0", "2405:201:d00e:8a1::7": "2405:201:d00e::", "::ffff:103.21.4.87": "103.21.4.0", "127.0.0.1": "127.0.0.1", "::1": "::1"} {
		store := &spantest.Store{}
		client := newAppWith(t, store, laravel.Options{Routes: laravel.Routes{API: func(route *routing.Router, _ *config.Config) {
			route.Get("/ip", func(r *web.Request) *web.Response {
				llmtrace.Trace(r, "x", llmtrace.TypeSpan, func(context.Context, *llmtrace.Span) (int, error) { return 0, nil })
				return web.Text("ok")
			})
		}}})
		client.WithIP(ip).Get("/api/ip").AssertOK()
		metadata := spantest.Field(t, spans(t, client.Context(), store)["x"], "metadata").(bson.D)
		spantest.AssertField(t, spantest.Field(t, metadata, "network").(bson.D), "ip", want)
	}
}
