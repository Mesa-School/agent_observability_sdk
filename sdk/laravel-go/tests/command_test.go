package tests

import (
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	"go.mongodb.org/mongo-driver/v2/mongo"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

func indexes(t *testing.T, spans *mongo.Collection) map[string]int32 {
	t.Helper()
	list, err := spans.Indexes().ListSpecifications(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int32{}
	for _, index := range list {
		found[index.Name] = 0
		if index.ExpireAfterSeconds != nil {
			found[index.Name] = *index.ExpireAfterSeconds
		}
	}
	return found
}

func TestTheMigrateCommandCreatesTheIndexesAndMayRunAgain(t *testing.T) {
	url, spans := spantest.Mongo(t)
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{llmtrace.New()}}, laraveltest.Env(map[string]string{
		"LLMTRACE_MONGO_URL": url, "LLMTRACE_DATABASE": spans.Database().Name()}))
	defer llmtrace.From(client.Context()).Close(client.Context())

	for range 2 {
		client.Command("llmtrace:migrate").AssertSuccessful()
	}
	got := indexes(t, spans)
	for _, name := range []string{"project_trace", "project_time", "project_user_time", "project_session_time"} {
		if _, ok := got[name]; !ok {
			t.Errorf("index %s is missing: %v", name, got)
		}
	}
	if _, ok := got["ttl_start_time"]; ok {
		t.Error("spans would expire without being asked to")
	}
	client.Command("llmtrace:migrate --ttl-days=30").AssertSuccessful()
	if ttl := indexes(t, spans)["ttl_start_time"]; ttl != 30*86400 {
		t.Errorf("spans expire after %d seconds", ttl)
	}
}

func TestTheMigrateCommandNeedsAMongoURL(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{llmtrace.New()}},
		laraveltest.Env(map[string]string{"LLMTRACE_MONGO_URL": ""}))
	client.Command("llmtrace:migrate").AssertFailed().AssertErrorOutputContains("LLMTRACE_MONGO_URL")
}

func TestSpansTravelFromAnApplicationToMongoDB(t *testing.T) {
	url, spans := spantest.Mongo(t)
	client := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{llmtrace.New()}}, laraveltest.Env(map[string]string{
		"LLMTRACE_MONGO_URL": url, "LLMTRACE_DATABASE": spans.Database().Name()}))
	defer llmtrace.From(client.Context()).Close(client.Context())
	_, span := llmtrace.Start(client.Context(), "answer", llmtrace.TypeAgent)
	span.End(nil)
	if err := llmtrace.From(client.Context()).Flush(client.Context()); err != nil {
		t.Fatal(err)
	}
	if n := spantest.Count(t, spans); n != 1 {
		t.Errorf("%d spans are stored, want 1; stats: %+v", n, llmtrace.From(client.Context()).Stats())
	}
}
