// Package mongostore writes spans to MongoDB.
package mongostore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	duplicateKey = 11000
	// writeTimeout keeps an unreachable server from holding a batch for the
	// driver's default of 30 seconds.
	writeTimeout = 10 * time.Second
)

// A Store keeps each span as one document whose _id is the span's id, so
// writing a batch again only adds the documents that are missing.
type Store struct {
	url, database, collection string

	mu     sync.Mutex
	client *mongo.Client
}

// New returns a store that connects when it is first used.
func New(url, database, collection string) *Store {
	return &Store{url: url, database: database, collection: collection}
}

// spans returns the collection, creating the client on first use.
func (s *Store) spans() (*mongo.Collection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		client, err := mongo.Connect(options.Client().ApplyURI(s.url).SetAppName("llmtrace"))
		if err != nil {
			// The driver's message can quote the URL, and with it the password.
			return nil, errors.New("LLMTRACE_MONGO_URL is not a valid MongoDB connection string, or its DNS lookup failed")
		}
		s.client = client
	}
	return s.client.Database(s.database).Collection(s.collection), nil
}

// Write stores documents. Those that are stored already are left as they are.
func (s *Store) Write(ctx context.Context, docs []any) error {
	spans, err := s.spans()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	// Unordered, so one bad document doesn't keep the rest from being stored.
	_, err = spans.InsertMany(ctx, docs, options.InsertMany().SetOrdered(false))
	return insertError(err)
}

// insertError returns nil when the only problem was documents that an earlier
// attempt had already stored.
func insertError(err error) error {
	var bulk mongo.BulkWriteException
	if !errors.As(err, &bulk) {
		return err
	}
	var codes []string
	for _, e := range bulk.WriteErrors {
		if code := fmt.Sprint(e.Code); e.Code != duplicateKey && !strings.Contains(strings.Join(codes, ", "), code) {
			codes = append(codes, code)
		}
	}
	if bulk.WriteConcernError != nil {
		codes = append(codes, fmt.Sprintf("write concern %d", bulk.WriteConcernError.Code))
	}
	if len(codes) == 0 {
		return nil
	}
	// Only codes: MongoDB's message can quote the rejected document.
	return fmt.Errorf("MongoDB rejected documents with error code %s", strings.Join(codes, ", "))
}

// Migrate creates the indexes that reading traces needs. Creating one that
// exists does nothing. With ttlDays, MongoDB deletes spans older than that.
func (s *Store) Migrate(ctx context.Context, ttlDays int) error {
	spans, err := s.spans()
	if err != nil {
		return err
	}
	index := func(name string, keys ...string) mongo.IndexModel {
		var fields bson.D
		for _, key := range keys {
			order := 1
			if key == "start_time" {
				order = -1 // newest first
			}
			fields = append(fields, bson.E{Key: key, Value: order})
		}
		return mongo.IndexModel{Keys: fields, Options: options.Index().SetName(name)}
	}
	indexes := []mongo.IndexModel{
		index("project_trace", "project_id", "trace_id"),
		index("project_time", "project_id", "start_time"),
		index("project_user_time", "project_id", "user_id", "start_time"),
		index("project_session_time", "project_id", "session_id", "start_time"),
	}
	if ttlDays > 0 {
		indexes = append(indexes, mongo.IndexModel{Keys: bson.D{{Key: "start_time", Value: 1}},
			Options: options.Index().SetName("ttl_start_time").SetExpireAfterSeconds(int32(ttlDays) * 86400)})
	}
	_, err = spans.Indexes().CreateMany(ctx, indexes)
	return err
}

// Close disconnects. Writing again connects again.
func (s *Store) Close(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		return nil
	}
	err := s.client.Disconnect(ctx)
	s.client = nil
	return err
}
