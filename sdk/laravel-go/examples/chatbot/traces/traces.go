// Package traces reads back what llmtrace wrote to MongoDB, for the Traces and
// Costs pages. Pages of your own could do the same.
package traces

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// ErrUnreachable says what to do when MongoDB doesn't answer.
var ErrUnreachable = errors.New("MongoDB can't be reached. If it runs on this machine, start it with: systemctl start mongod. If it is on Atlas, check that your IP address is on its access list.")

// A Reader reads the collection that llmtrace writes to.
type Reader struct {
	URL, Database, Collection, Project string

	mu      sync.Mutex
	client  *mongo.Client
	indexed sync.Once
}

// database returns the database, connecting on first use.
func (r *Reader) database() (*mongo.Database, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client == nil {
		client, err := mongo.Connect(options.Client().ApplyURI(r.URL).SetServerSelectionTimeout(3 * time.Second).
			SetBSONOptions(&options.BSONOptions{DefaultDocumentMap: true}))
		if err != nil { // its message can quote the URL, and with it the password
			return nil, errors.New("LLMTRACE_MONGO_URL is not a valid MongoDB connection string")
		}
		r.client = client
	}
	return r.client.Database(r.Database), nil
}

// spans returns the collection of spans.
func (r *Reader) spans() (*mongo.Collection, error) {
	db, err := r.database()
	if err != nil {
		return nil, err
	}
	return db.Collection(r.Collection), nil
}

// Server returns the address from the connection string, without the password.
func (r *Reader) Server() string {
	_, address, _ := strings.Cut(r.URL, "://")
	address = address[strings.LastIndex(address, "@")+1:]
	if end := strings.IndexAny(address, "/?"); end >= 0 {
		address = address[:end]
	}
	return address
}

// Close disconnects.
func (r *Reader) Close(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client == nil {
		return nil
	}
	err := r.client.Disconnect(ctx)
	r.client = nil
	return err
}

// Dollars is an exact amount, kept as text because a float would round it.
type Dollars string

// UnmarshalBSONValue implements bson.ValueUnmarshaler.
func (d *Dollars) UnmarshalBSONValue(kind byte, data []byte) error {
	amount, ok := bson.RawValue{Type: bson.Type(kind), Value: data}.Decimal128OK()
	if !ok {
		return fmt.Errorf("a cost is stored as %s, not as decimal", bson.Type(kind))
	}
	*d = Dollars(amount.String())
	return nil
}

// MarshalJSON writes the amount as a number, or null when it is unknown.
func (d Dollars) MarshalJSON() ([]byte, error) {
	if d == "" {
		return []byte("null"), nil
	}
	return json.Marshal(json.Number(d))
}

// Totals add up a group of spans.
type Totals struct {
	Turns        int64   `bson:"turns" json:"turns"`
	LLMCalls     int64   `bson:"llm_calls" json:"llm_calls"`
	ToolCalls    int64   `bson:"tool_calls" json:"tool_calls"`
	Errors       int64   `bson:"errors" json:"errors"`
	InputTokens  int64   `bson:"input_tokens" json:"input_tokens"`
	OutputTokens int64   `bson:"output_tokens" json:"output_tokens"`
	Cost         Dollars `bson:"cost_usd" json:"cost_usd"`
}

var zero, _ = bson.ParseDecimal128("0")

// totals groups spans by key and adds them up.
func totals(key any) bson.D {
	sum := func(value any) bson.M { return bson.M{"$sum": value} }
	count := func(condition bson.M) bson.M { return sum(bson.M{"$cond": bson.A{condition, 1, 0}}) }
	is := func(field, value string) bson.M { return bson.M{"$eq": bson.A{"$" + field, value}} }
	return bson.D{{Key: "$group", Value: bson.M{
		"_id":        key,
		"turns":      count(bson.M{"$eq": bson.A{bson.M{"$type": "$parent_span_id"}, "missing"}}),
		"llm_calls":  count(is("type", "llm")),
		"tool_calls": count(is("type", "tool")),
		"errors":     count(is("status", "error")),
		// What the model read includes what it had in its cache.
		"input_tokens": sum(bson.M{"$add": bson.A{bson.M{"$ifNull": bson.A{"$input_tokens", 0}},
			bson.M{"$ifNull": bson.A{"$cache_read_tokens", 0}}, bson.M{"$ifNull": bson.A{"$cache_write_tokens", 0}}}}),
		"output_tokens": sum("$output_tokens"),
		"cost_usd":      sum(bson.M{"$ifNull": bson.A{"$cost_usd", zero}}),
	}}}
}

// A span is one stored document.
type span struct {
	ID         string         `bson:"_id"`
	TraceID    string         `bson:"trace_id"`
	Parent     string         `bson:"parent_span_id"`
	Start      time.Time      `bson:"start_time"`
	End        time.Time      `bson:"end_time"`
	Duration   *float64       `bson:"duration_ms"`
	UserID     string         `bson:"user_id"`
	SessionID  string         `bson:"session_id"`
	Type       string         `bson:"type"`
	Name       string         `bson:"name"`
	Status     string         `bson:"status"`
	Error      string         `bson:"error"`
	Provider   string         `bson:"provider"`
	Model      string         `bson:"model"`
	Input      int64          `bson:"input_tokens"`
	CacheRead  int64          `bson:"cache_read_tokens"`
	CacheWrite int64          `bson:"cache_write_tokens"`
	Output     int64          `bson:"output_tokens"`
	Reasoning  int64          `bson:"reasoning_tokens"`
	Cost       Dollars        `bson:"cost_usd"`
	CostSource string         `bson:"cost_source"`
	Asked      any            `bson:"input"`
	Answered   any            `bson:"output"`
	Metadata   metadata       `bson:"metadata"`
	Attributes map[string]any `bson:"attributes"`
	UsageRaw   any            `bson:"usage_raw"`
}

func (s *span) milliseconds() float64 {
	if s.Duration != nil {
		return *s.Duration
	}
	return float64(s.End.Sub(s.Start).Milliseconds()) // stored by the Python SDK, or before duration_ms
}

// metadata is the block that llmtrace stores about the device, network, request,
// client and server.
type metadata map[string]map[string]any

// from sums up who asked, such as "mobile, Pixel 10, Android 16, Chrome 143, IN".
func (m metadata) from() string {
	text := func(block, field string) string { s, _ := m[block][field].(string); return s }
	system := text("client", "os") // knows Windows 11 from 10, which the header doesn't tell
	if system == "" {
		system = strings.TrimSpace(text("device", "os") + " " + text("device", "os_version"))
	}
	parts := []string{text("device", "type"), cmp.Or(text("client", "model"), text("device", "model")), system,
		strings.TrimSpace(text("device", "browser") + " " + text("device", "browser_version")),
		text("network", "ip"), text("network", "country"), text("client", "timezone")}
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), ", ")
}

// A Trace is one turn of the agent.
type Trace struct {
	ID           string    `json:"id"`
	Time         time.Time `json:"time"`
	UserID       string    `json:"user_id"`
	SessionID    string    `json:"session_id"`
	From         string    `json:"from,omitzero"` // the device and where it is
	Question     any       `json:"question"`
	Answer       any       `json:"answer"`
	Failed       bool      `json:"failed"`
	Milliseconds float64   `json:"milliseconds"`
	Totals
}

// maxTraces is how many turns the Traces page lists.
const maxTraces = 50

// Recent returns the latest turns, newest first. An empty user or session
// means all of them.
func (r *Reader) Recent(ctx context.Context, userID, sessionID string) ([]Trace, error) {
	match := bson.M{"project_id": r.Project, "parent_span_id": bson.M{"$exists": false}}
	if userID != "" {
		match["user_id"] = userID
	}
	if sessionID != "" {
		match["session_id"] = sessionID
	}
	return r.traces(ctx, match)
}

func (r *Reader) traces(ctx context.Context, match bson.M) ([]Trace, error) {
	spans, err := r.spans()
	if err != nil {
		return nil, err
	}
	var roots []span
	found, err := spans.Find(ctx, match, options.Find().SetSort(bson.D{{Key: "start_time", Value: -1}, {Key: "_id", Value: -1}}).SetLimit(maxTraces))
	if err := all(ctx, found, err, &roots); err != nil {
		return nil, err
	}
	traces, ids := make([]Trace, len(roots)), make(bson.A, len(roots))
	at := map[string]*Trace{}
	for i, s := range roots {
		traces[i] = Trace{ID: s.TraceID, Time: s.Start, UserID: s.UserID, SessionID: s.SessionID, From: s.Metadata.from(), Question: s.Asked, Answer: s.Answered,
			Failed: s.Status == "error", Milliseconds: s.milliseconds()}
		ids[i] = s.TraceID
		at[s.TraceID] = &traces[i]
	}
	var sums []struct {
		ID     string `bson:"_id"`
		Totals `bson:",inline"`
	}
	cursor, err := spans.Aggregate(ctx, bson.A{
		bson.D{{Key: "$match", Value: bson.M{"project_id": r.Project, "trace_id": bson.M{"$in": ids}}}}, totals("$trace_id")})
	if err := all(ctx, cursor, err, &sums); err != nil {
		return nil, err
	}
	for _, s := range sums {
		at[s.ID].Totals = s.Totals
	}
	return traces, nil
}

// A Step is one span of a trace, placed in its tree and on its timeline.
type Step struct {
	ID              string         `json:"id"`
	Depth           int            `json:"depth"`
	Type            string         `json:"type"`
	Name            string         `json:"name"`
	Status          string         `json:"status"`
	Error           string         `json:"error,omitzero"`
	Offset          int64          `json:"offset_ms"`
	Milliseconds    float64        `json:"milliseconds"`
	Provider        string         `json:"provider,omitzero"`
	Model           string         `json:"model,omitzero"`
	InputTokens     int64          `json:"input_tokens"`
	CachedTokens    int64          `json:"cached_tokens"`
	OutputTokens    int64          `json:"output_tokens"`
	ReasoningTokens int64          `json:"reasoning_tokens"`
	Cost            Dollars        `json:"cost_usd"`
	CostSource      string         `json:"cost_source,omitzero"`
	Input           any            `json:"input"`
	Output          any            `json:"output"`
	Metadata        metadata       `json:"metadata"`
	Attributes      map[string]any `json:"attributes"`
	UsageRaw        any            `json:"usage_raw"`
}

// Get returns a turn and its steps, in the order they started. It returns nil
// while the turn isn't stored yet, which can take a second.
func (r *Reader) Get(ctx context.Context, id string) (*Trace, []Step, error) {
	// The turn itself ends last, so once it is stored, its steps are too.
	found, err := r.traces(ctx, bson.M{"project_id": r.Project, "trace_id": id, "parent_span_id": bson.M{"$exists": false}})
	if err != nil || len(found) == 0 {
		return nil, nil, err
	}
	spans, err := r.spans()
	if err != nil {
		return nil, nil, err
	}
	var stored []span
	// Ids sort in the order the spans were started, which start_time can't tell
	// for two spans within a millisecond.
	cursor, err := spans.Find(ctx, bson.M{"project_id": r.Project, "trace_id": id}, options.Find().SetSort(bson.D{{Key: "start_time", Value: 1}, {Key: "_id", Value: 1}}))
	if err := all(ctx, cursor, err, &stored); err != nil {
		return nil, nil, err
	}
	steps := make([]Step, len(stored))
	depth := map[string]int{"": -1}
	for i, s := range stored {
		depth[s.ID] = depth[s.Parent] + 1 // a parent starts, and so comes, before its children
		steps[i] = Step{ID: s.ID, Depth: depth[s.ID], Type: s.Type, Name: s.Name, Status: s.Status, Error: s.Error,
			Offset: s.Start.Sub(stored[0].Start).Milliseconds(), Milliseconds: s.milliseconds(), Provider: s.Provider, Model: s.Model,
			InputTokens: s.Input + s.CacheRead + s.CacheWrite, CachedTokens: s.CacheRead, OutputTokens: s.Output, ReasoningTokens: s.Reasoning,
			Cost: s.Cost, CostSource: s.CostSource, Input: s.Asked, Output: s.Answered, Metadata: s.Metadata, Attributes: s.Attributes, UsageRaw: s.UsageRaw}
	}
	return &found[0], steps, nil
}

// Costs is what the Costs page shows about a period.
type Costs struct {
	Totals
	// Half of the LLM calls took at most P50 milliseconds, and 95% at most P95.
	P50 *float64 `json:"p50_ms"`
	P95 *float64 `json:"p95_ms"`
	// Quarters holds each quarter of an hour with an LLM call. The page adds them
	// up to the hours and days of whoever is looking, in any time zone.
	Quarters []Group `json:"quarters"`
	Models   []Group `json:"models"`
	Users    []Group `json:"users"`
}

// A Group is the total of one quarter of an hour, model or user.
type Group struct {
	Key    any `bson:"_id" json:"key"`
	Totals `bson:",inline"`
}

// Costs adds up the last hours.
func (r *Reader) Costs(ctx context.Context, hours int) (*Costs, error) {
	spans, err := r.spans()
	if err != nil {
		return nil, err
	}
	llm := bson.D{{Key: "$match", Value: bson.M{"type": "llm"}}}
	oldestFirst := bson.D{{Key: "$sort", Value: bson.D{{Key: "_id", Value: 1}}}}
	dearestFirst := bson.D{{Key: "$sort", Value: bson.D{{Key: "cost_usd", Value: -1}, {Key: "_id", Value: 1}}}}
	var result []struct {
		All      []Totals
		Latency  []struct{ Percentiles []*float64 }
		Quarters []Group
		Models   []Group
		Users    []Group
	}
	cursor, err := spans.Aggregate(ctx, bson.A{
		bson.D{{Key: "$match", Value: bson.M{"project_id": r.Project, "start_time": bson.M{"$gte": time.Now().Add(-time.Duration(hours) * time.Hour)}}}},
		bson.D{{Key: "$facet", Value: bson.M{
			"all": bson.A{totals(nil)},
			"latency": bson.A{llm, bson.D{{Key: "$group", Value: bson.M{"_id": nil, "percentiles": bson.M{"$percentile": bson.M{
				"input": bson.M{"$subtract": bson.A{"$end_time", "$start_time"}}, "p": bson.A{0.5, 0.95}, "method": "approximate"}}}}}},
			"quarters": bson.A{llm, totals(bson.M{"$dateTrunc": bson.M{"date": "$start_time", "unit": "minute", "binSize": 15}}), oldestFirst},
			"models":   bson.A{llm, totals("$model"), dearestFirst},
			"users":    bson.A{totals("$user_id"), dearestFirst},
		}}},
	})
	if err := all(ctx, cursor, err, &result); err != nil {
		return nil, err
	}
	found := result[0] // $facet always returns one document
	costs := &Costs{Quarters: found.Quarters, Models: found.Models, Users: found.Users}
	if len(found.All) > 0 {
		costs.Totals = found.All[0]
	}
	if len(found.Latency) > 0 {
		costs.P50, costs.P95 = found.Latency[0].Percentiles[0], found.Latency[0].Percentiles[1]
	}
	return costs, nil
}

// all reads a query's results, and turns the error of a server that doesn't
// answer into one that says what to do.
func all(ctx context.Context, cursor *mongo.Cursor, err error, into any) error {
	if err == nil {
		err = cursor.All(ctx, into)
	}
	if mongo.IsTimeout(err) || mongo.IsNetworkError(err) {
		return ErrUnreachable
	}
	return err
}
