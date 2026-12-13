package tests

import (
	"slices"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.mongodb.org/mongo-driver/v2/bson"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

// These go through an application, because Register passes each setting on to
// the package that uses it. One that got lost on the way would do nothing.

func TestTheContentSettingsReachWhatIsStored(t *testing.T) {
	client, store := newApp(t, func(c *llmtrace.Config) {
		c.Project, c.Environment, c.Release = "shop", "staging", "v7"
		c.CaptureContent, c.MaxFieldChars = true, 30
		c.Mask = func(v any) any {
			s, _ := v.(string)
			return strings.ReplaceAll(s, "ann@example.com", "[email]")
		}
	})
	_, span := llmtrace.Start(client.Context(), "step", llmtrace.TypeTool)
	span.SetInput("mail ann@example.com")
	span.SetOutput(strings.Repeat("x", 100))
	span.End(spantest.ErrDown)

	doc := spans(t, client.Context(), store)["step"]
	spantest.AssertField(t, doc, "project_id", "shop")
	spantest.AssertField(t, doc, "input", "mail [email]")
	spantest.AssertField(t, spantest.Field(t, doc, "output").(bson.D), "_truncated", true)
	spantest.AssertField(t, doc, "error", "error: "+spantest.ErrDown.Error()) // the message is content
	attributes := spantest.Field(t, doc, "attributes").(bson.D)
	spantest.AssertField(t, attributes, "environment", "staging")
	spantest.AssertField(t, attributes, "release", "v7")
}

func TestTheQueueSettingsReachTheExporter(t *testing.T) {
	writing, release := make(chan struct{}), make(chan struct{})
	store := &spantest.Store{OnWrite: func(attempt int) error {
		if attempt == 1 {
			close(writing)
			<-release
		}
		return nil
	}}
	client := newAppWith(t, store, laravel.Options{}, func(c *llmtrace.Config) { c.BatchSize, c.MaxQueue = 2, 4 })
	step := func() {
		_, span := llmtrace.Start(client.Context(), "step", llmtrace.TypeTool)
		span.End(nil)
	}
	step()
	<-writing // the first span is being written, so the next ones have to wait
	for range 5 {
		step()
	}
	if s := llmtrace.From(client.Context()).Stats(); s.DroppedOverflow != 1 {
		t.Errorf("%d spans found the queue of 4 full, want 1", s.DroppedOverflow)
	}
	close(release)
	if err := llmtrace.From(client.Context()).Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if want := []int{1, 2, 2}; !slices.Equal(store.Batches, want) {
		t.Errorf("wrote batches of %v, want %v", store.Batches, want)
	}
}

func TestTheRetrySettingReachesTheExporter(t *testing.T) {
	store := &spantest.Store{OnWrite: func(int) error { return spantest.ErrDown }}
	client := newAppWith(t, store, laravel.Options{}, func(c *llmtrace.Config) { c.MaxRetries = 1 })
	_, span := llmtrace.Start(client.Context(), "step", llmtrace.TypeTool)
	span.End(nil)
	if err := llmtrace.From(client.Context()).Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(store.Attempts) != 2 {
		t.Errorf("tried %d times, want 2", len(store.Attempts))
	}
}
