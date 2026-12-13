package mongostore

import (
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/cost"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/record"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

func testStore(t *testing.T) (*Store, *mongo.Collection) {
	t.Helper()
	url, spans := spantest.Mongo(t)
	store := New(url, spans.Database().Name(), spans.Name())
	t.Cleanup(func() { store.Close(t.Context()) })
	return store, spans
}

func testDocument(id string) any {
	return record.Document(&record.Record{TraceID: "t", SpanID: id, Type: record.TypeLLM, Name: "chat", Status: "ok",
		Start: spantest.CallTime, End: spantest.CallTime.Add(time.Second), Provider: "openai", Model: "gpt-6.2-sol",
		Usage: map[string]any{"prompt_tokens": 60000, "completion_tokens": 2000}, UsageKind: cost.UsageOpenAIChat,
		Input: []map[string]string{{"role": "user", "content": "Where is my order?"}},
	}, &record.Options{Project: "p", CaptureContent: true, MaxFieldChars: 20_000, Prices: spantest.Prices()})
}

func TestASpanIsStoredWithTheTypesThePythonSDKUses(t *testing.T) {
	store, spans := testStore(t)
	if err := store.Write(t.Context(), []any{testDocument("a")}); err != nil {
		t.Fatal(err)
	}
	var doc bson.Raw
	// How the trace viewer finds root spans, and sums their cost.
	err := spans.FindOne(t.Context(), bson.D{{Key: "project_id", Value: "p"},
		{Key: "parent_span_id", Value: bson.D{{Key: "$exists", Value: false}}}}).Decode(&doc)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bson.Type{"_id": bson.TypeString, "start_time": bson.TypeDateTime,
		"cost_usd": bson.TypeDecimal128, "tags": bson.TypeArray, "input": bson.TypeArray,
		"input_tokens": bson.TypeInt64, "attributes": bson.TypeEmbeddedDocument, "usage_raw": bson.TypeEmbeddedDocument} {
		if got := doc.Lookup(name).Type; got != want {
			t.Errorf("%s is stored as %s, want %s", name, got, want)
		}
	}
	if got := doc.Lookup("start_time").Time(); !got.Equal(spantest.CallTime) {
		t.Errorf("start_time = %s, want %s", got, spantest.CallTime)
	}
}

func TestARetriedBatchDoesNotDuplicateSpans(t *testing.T) {
	store, spans := testStore(t)
	batch := []any{testDocument("a"), testDocument("b")}
	for range 2 {
		if err := store.Write(t.Context(), batch); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Write(t.Context(), append(batch, testDocument("new"))); err != nil {
		t.Fatal(err)
	}
	if n := spantest.Count(t, spans); n != 3 {
		t.Errorf("%d spans are stored, want 3", n)
	}
}

func TestARejectedDocumentIsAnErrorThatDoesNotRevealIt(t *testing.T) {
	store, spans := testStore(t)
	validator := bson.D{{Key: "create", Value: spans.Name()}, {Key: "validator", Value: bson.D{{Key: "$jsonSchema",
		Value: bson.D{{Key: "properties", Value: bson.D{{Key: "input", Value: bson.D{{Key: "bsonType", Value: "int"}}}}}}}}}}
	if err := spans.Database().RunCommand(t.Context(), validator).Err(); err != nil {
		t.Fatal(err)
	}
	err := store.Write(t.Context(), []any{testDocument("a")})
	if err == nil {
		t.Fatal("the rejected document was reported as written")
	}
	if strings.Contains(err.Error(), "Where is my order?") || !strings.Contains(err.Error(), "121") {
		t.Errorf("the error should give MongoDB's code and not the content: %v", err)
	}
}

func TestABatchThatMayNotHaveBeenReplicatedIsWrittenAgain(t *testing.T) {
	duplicate := mongo.BulkWriteException{WriteErrors: []mongo.BulkWriteError{{WriteError: mongo.WriteError{Code: duplicateKey}}}}
	if err := insertError(duplicate); err != nil {
		t.Errorf("a batch that was already stored is an error: %v", err)
	}
	duplicate.WriteConcernError = &mongo.WriteConcernError{Code: 64}
	if err := insertError(duplicate); err == nil {
		t.Error("a write concern error was ignored")
	}
}

func TestAnUnreachableServerIsAnErrorWithoutThePassword(t *testing.T) {
	store := New("mongodb://user:hunter2@127.0.0.1:1/?serverSelectionTimeoutMS=200", "d", "c")
	defer store.Close(t.Context())
	if err := store.Write(t.Context(), []any{testDocument("a")}); err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("err = %v", err)
	}
	broken := New("mongodb://user:hunter2%zz@db", "d", "c")
	if err := broken.Write(t.Context(), []any{testDocument("a")}); err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("err = %v", err)
	}
}
