// Package spantest holds what the tests of several packages share.
package spantest

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/cost"
)

// CallTime is when the calls in tests happen.
var CallTime = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

// ErrDown is the error of a server that can't be reached.
var ErrDown = errors.New("the server is down")

// OpenAIUsage costs 0.045 with [Prices].
const OpenAIUsage = `{"prompt_tokens": 60000, "completion_tokens": 2000, "prompt_tokens_details": {"cached_tokens": 50000}}`

// Prices returns a table, version "p1", with prices for gpt-6.2-sol.
func Prices() *cost.PriceTable {
	table, err := cost.ParsePrices([]byte(`{"version": "p1", "models": [
		{"id": "gpt-6.2-sol", "usd_per_million": {"input": 2.0, "cache_read": 0.1, "output": 10.0}}]}`))
	if err != nil {
		panic(err)
	}
	return table
}

// A Store records what the exporter writes. OnWrite, when set, runs first and
// may fail, block or panic like a database in trouble.
type Store struct {
	OnWrite func(attempt int) error

	mu sync.Mutex
	// Attempts are the times at which a batch was written or failed to be.
	Attempts []time.Time
	// Batches are the sizes of the batches that were written.
	Batches []int
	docs    []any
}

// Write implements export.Store.
func (s *Store) Write(_ context.Context, docs []any) error {
	s.mu.Lock()
	s.Attempts = append(s.Attempts, time.Now())
	attempt := len(s.Attempts)
	s.mu.Unlock()
	if s.OnWrite != nil {
		if err := s.OnWrite(attempt); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Batches = append(s.Batches, len(docs))
	s.docs = append(s.docs, docs...)
	return nil
}

// Close implements export.Store.
func (s *Store) Close(context.Context) error { return nil }

// Written returns the stored documents.
func (s *Store) Written() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]any(nil), s.docs...)
}

// Field returns a stored field, and fails the test when it was left out.
func Field(t *testing.T, doc bson.D, name string) any {
	t.Helper()
	for _, e := range doc {
		if e.Key == name {
			return e.Value
		}
	}
	t.Fatalf("the document has no %q: %v", name, doc)
	return nil
}

// AssertField checks a stored field.
func AssertField(t *testing.T, doc bson.D, name string, want any) {
	t.Helper()
	if got := Field(t, doc, name); !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", name, got, want)
	}
}

// AssertNoField checks that fields were left out.
func AssertNoField(t *testing.T, doc bson.D, names ...string) {
	t.Helper()
	for _, e := range doc {
		for _, name := range names {
			if e.Key == name {
				t.Errorf("%s = %v, want the field left out", name, e.Value)
			}
		}
	}
}

// Decimal128 is how a cost is stored.
func Decimal128(t *testing.T, s string) bson.Decimal128 {
	t.Helper()
	d, err := bson.ParseDecimal128(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Mongo creates a database on a real server, and deletes it after the test. Set
// LLMTRACE_TEST_MONGO_URL to run the tests that use it.
func Mongo(t *testing.T) (url string, spans *mongo.Collection) {
	t.Helper()
	url = os.Getenv("LLMTRACE_TEST_MONGO_URL")
	if url == "" {
		t.Skip("set LLMTRACE_TEST_MONGO_URL to test against a MongoDB server")
	}
	client, err := mongo.Connect(options.Client().ApplyURI(url))
	if err != nil {
		t.Fatal(err)
	}
	database := client.Database("llmtrace_test_" + strings.ToLower(rand.Text()[:16]))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := database.Drop(ctx); err != nil {
			t.Errorf("the test database %s was not deleted: %v", database.Name(), err)
		}
		client.Disconnect(ctx)
	})
	return url, database.Collection("llm_spans")
}

// Count returns how many spans are stored.
func Count(t *testing.T, spans *mongo.Collection) int64 {
	t.Helper()
	n, err := spans.CountDocuments(t.Context(), bson.D{})
	if err != nil {
		t.Fatal(err)
	}
	return n
}
