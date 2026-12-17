package traces

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/metrics"
)

// Where the load tests are kept, beside the spans. MongoDB deletes samples after
// keepDays, and keeps the runs themselves.
const (
	serverMetrics = "server_metrics"
	loadRuns      = "load_runs"
	loadSamples   = "load_samples"
	keepDays      = 14
)

// collection returns one of the load test collections, and makes their indexes
// the first time.
func (r *Reader) collection(ctx context.Context, name string) (*mongo.Collection, error) {
	db, err := r.database()
	if err != nil {
		return nil, err
	}
	r.indexed.Do(func() {
		expire := options.Index().SetExpireAfterSeconds(keepDays * 86400)
		// An error here shows up again when the documents are written.
		db.Collection(serverMetrics).Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "time", Value: 1}}, Options: expire})
		db.Collection(loadSamples).Indexes().CreateMany(ctx, []mongo.IndexModel{
			{Keys: bson.D{{Key: "run_id", Value: 1}, {Key: "time", Value: 1}}},
			{Keys: bson.D{{Key: "time", Value: 1}}, Options: expire},
		})
		db.Collection(loadRuns).Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "started", Value: -1}}})
	})
	return db.Collection(name), nil
}

// SaveSample stores a sample of one of the chatbot's servers.
func (r *Reader) SaveSample(ctx context.Context, s metrics.Sample) error {
	samples, err := r.collection(ctx, serverMetrics)
	if err == nil {
		_, err = samples.InsertOne(ctx, s)
	}
	return unreachable(err)
}

// A Run is one load test.
type Run struct {
	ID   string `bson:"_id" json:"id"`
	Name string `bson:"name" json:"name"`
	// Target is the chatbot that was sent the questions.
	Target string `bson:"target" json:"target"`
	// Plan is how many questions a second to send, and for how long, such as
	// "1m:50,5m:500": rise to 50 a second over a minute, then to 500 over five.
	Plan string `bson:"plan" json:"plan"`
	// PeakRate is the most questions a second that the plan sends.
	PeakRate float64 `bson:"peak_rate" json:"peak_rate"`
	// From is the machine that sent them.
	From    string     `bson:"from" json:"from"`
	Started time.Time  `bson:"started" json:"started"`
	Updated time.Time  `bson:"updated" json:"-"`
	Ended   *time.Time `bson:"ended,omitempty" json:"ended"`
	// Status is running, finished or stopped. A run whose load generator went
	// away without a word is shown as lost.
	Status  string      `bson:"status" json:"status"`
	Summary *RunSummary `bson:"summary,omitempty" json:"summary"`
}

// A RunSummary is how a load test went, as the load generator saw it.
type RunSummary struct {
	Sent     int64 `bson:"sent" json:"sent"`
	Answered int64 `bson:"answered" json:"answered"`
	Failed   int64 `bson:"failed" json:"failed"`
	// Skipped counts the questions that weren't sent, because as many as the
	// load generator may wait for at once were still waiting.
	Skipped int64 `bson:"skipped" json:"skipped"`
	// Failures counts them by reason: a status such as "502", "timeout" or
	// "connection".
	Failures map[string]int64 `bson:"failures" json:"failures"`
	// How long the answers took, in milliseconds.
	P50 *float64 `bson:"p50_ms" json:"p50_ms"`
	P95 *float64 `bson:"p95_ms" json:"p95_ms"`
	P99 *float64 `bson:"p99_ms" json:"p99_ms"`
	// BestMinute is the most answers in a minute.
	BestMinute int64 `bson:"best_minute" json:"best_minute"`
	// What the servers saw during the run.
	PeakCPU      *float64 `bson:"peak_cpu,omitempty" json:"peak_cpu"`
	SpansWritten int64    `bson:"spans_written" json:"spans_written"`
	SpansDropped int64    `bson:"spans_dropped" json:"spans_dropped"`
}

// A RunSample is a few seconds of a run.
type RunSample struct {
	RunID   string    `bson:"run_id" json:"-"`
	Time    time.Time `bson:"time" json:"time"`
	Seconds float64   `bson:"seconds" json:"seconds"`
	// Rate is how many questions a second the plan sent at the end.
	Rate     float64         `bson:"rate" json:"rate"`
	Sent     int64           `bson:"sent" json:"sent"`
	Answered int64           `bson:"answered" json:"answered"`
	Failed   int64           `bson:"failed" json:"failed"`
	Skipped  int64           `bson:"skipped" json:"skipped"`
	InFlight int64           `bson:"in_flight" json:"in_flight"`
	Latency  metrics.Latency `bson:"latency" json:"-"`
}

// StartRun stores a run that has started.
func (r *Reader) StartRun(ctx context.Context, run *Run) error {
	runs, err := r.collection(ctx, loadRuns)
	if err == nil {
		run.Status, run.Updated = "running", run.Started
		_, err = runs.InsertOne(ctx, run)
	}
	return unreachable(err)
}

// SaveRunSample stores a sample of a run.
func (r *Reader) SaveRunSample(ctx context.Context, s RunSample) error {
	samples, err := r.collection(ctx, loadSamples)
	if err != nil {
		return err
	}
	if _, err := samples.InsertOne(ctx, s); err != nil {
		return unreachable(err)
	}
	runs, _ := r.collection(ctx, loadRuns)
	_, err = runs.UpdateByID(ctx, s.RunID, bson.M{"$set": bson.M{"updated": s.Time}})
	return unreachable(err)
}

// FinishRun stores how a run ended, and adds what the servers saw meanwhile.
func (r *Reader) FinishRun(ctx context.Context, run *Run) error {
	view, err := r.Load(ctx, LoadQuery{From: run.Started, To: *run.Ended})
	if err != nil {
		return err
	}
	for _, p := range view.Points {
		if p.CPU != nil && (run.Summary.PeakCPU == nil || *p.CPU > *run.Summary.PeakCPU) {
			run.Summary.PeakCPU = p.CPU
		}
		run.Summary.SpansWritten += p.spansWritten
		run.Summary.SpansDropped += p.SpansDropped
	}
	runs, err := r.collection(ctx, loadRuns)
	if err == nil {
		_, err = runs.UpdateByID(ctx, run.ID, bson.M{"$set": bson.M{"status": run.Status, "ended": run.Ended, "updated": run.Ended, "summary": run.Summary}})
	}
	return unreachable(err)
}

// Runs returns the latest runs, newest first.
func (r *Reader) Runs(ctx context.Context) ([]Run, error) {
	runs, err := r.collection(ctx, loadRuns)
	if err != nil {
		return nil, err
	}
	var found []Run
	cursor, err := runs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{Key: "started", Value: -1}}).SetLimit(25))
	if err := all(ctx, cursor, err, &found); err != nil {
		return nil, err
	}
	for i := range found {
		found[i].settle()
	}
	return found, nil
}

// lostAfter is how long a running load generator may stay silent.
const lostAfter = time.Minute

// settle shows a run whose load generator went away as lost.
func (run *Run) settle() {
	if run.Status == "running" && time.Since(run.Updated) > lostAfter {
		run.Status, run.Ended = "lost", &run.Updated
	}
}

// A LoadQuery picks what the Load test page shows: a run, or the last minutes.
type LoadQuery struct {
	Run      string
	Minutes  int
	From, To time.Time
}

// A Load is what the servers and the load generator did over a time.
type Load struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Step   int       `json:"step_seconds"`
	Points []Point   `json:"points"`
	// Hosts are the servers that sent a sample in the last half minute.
	Hosts []metrics.Sample `json:"hosts"`
	Run   *Run             `json:"run"`
}

// A Point adds up one step of time. Rates are per minute, times in
// milliseconds, and a value is null when nobody reported it.
type Point struct {
	Time time.Time `json:"time"`
	// What the chatbot's servers did, all of them together.
	Requests    *float64 `json:"requests"`
	Chats       *float64 `json:"chats"`
	ChatsFailed *float64 `json:"chats_failed"`
	P50         *float64 `json:"p50_ms"`
	P95         *float64 `json:"p95_ms"`
	P99         *float64 `json:"p99_ms"`
	// CPU is the busiest server's share of its machine, from 0 to 100.
	CPU        *float64 `json:"cpu"`
	HostCPU    *float64 `json:"host_cpu"`
	MemoryMB   *float64 `json:"memory_mb"`
	InFlight   *float64 `json:"in_flight"`
	Goroutines *float64 `json:"goroutines"`
	// SpansPerSecond is how many spans reached MongoDB a second.
	SpansPerSecond *float64 `json:"spans_per_second"`
	SpansDropped   int64    `json:"spans_dropped"`
	SpansPending   *float64 `json:"spans_pending"`
	spansWritten   int64
	// What the load generator did.
	Planned        *float64 `json:"planned"`
	Sent           *float64 `json:"sent"`
	Answered       *float64 `json:"answered"`
	Failed         *float64 `json:"failed"`
	Skipped        *float64 `json:"skipped"`
	ClientP95      *float64 `json:"client_p95_ms"`
	ClientInFlight *float64 `json:"client_in_flight"`
}

// maxPoints keeps a chart readable.
const maxPoints = 360

// Load returns what happened over the time that q picks.
func (r *Reader) Load(ctx context.Context, q LoadQuery) (*Load, error) {
	view := &Load{From: q.From, To: q.To}
	if q.Run != "" {
		runs, err := r.collection(ctx, loadRuns)
		if err != nil {
			return nil, err
		}
		var run Run
		if err := runs.FindOne(ctx, bson.M{"_id": q.Run}).Decode(&run); err != nil {
			if errors.Is(err, mongo.ErrNoDocuments) {
				return nil, nil
			}
			return nil, unreachable(err)
		}
		run.settle()
		view.Run = &run
		view.From, view.To = run.Started.Add(-30*time.Second), time.Now()
		if run.Ended != nil && run.Ended.Add(30*time.Second).Before(view.To) {
			view.To = run.Ended.Add(30 * time.Second)
		}
	} else if q.Minutes > 0 {
		view.To = time.Now()
		view.From = view.To.Add(-time.Duration(q.Minutes) * time.Minute)
	}
	// At least two samples of five seconds fall in each step.
	view.Step = max(10, int(math.Ceil(view.To.Sub(view.From).Seconds()/maxPoints/10))*10)
	step := time.Duration(view.Step) * time.Second
	view.From = view.From.Truncate(step)
	window := bson.M{"time": bson.M{"$gt": view.From, "$lte": view.To}}

	var servers []metrics.Sample
	samples, err := r.collection(ctx, serverMetrics)
	if err != nil {
		return nil, err
	}
	cursor, err := samples.Find(ctx, window, options.Find().SetSort(bson.D{{Key: "time", Value: 1}}))
	if err := all(ctx, cursor, err, &servers); err != nil {
		return nil, err
	}
	var generated []RunSample
	if view.Run != nil {
		samples, _ := r.collection(ctx, loadSamples)
		cursor, err := samples.Find(ctx, bson.M{"run_id": view.Run.ID, "time": window["time"]}, options.Find().SetSort(bson.D{{Key: "time", Value: 1}}))
		if err := all(ctx, cursor, err, &generated); err != nil {
			return nil, err
		}
	} else {
		// The runs going on now.
		runs, _ := r.collection(ctx, loadRuns)
		var running []Run
		cursor, err := runs.Find(ctx, bson.M{"status": "running", "updated": bson.M{"$gt": time.Now().Add(-lostAfter)}})
		if err := all(ctx, cursor, err, &running); err != nil {
			return nil, err
		}
		if len(running) > 0 {
			ids := make(bson.A, len(running))
			for i, run := range running {
				ids[i] = run.ID
			}
			view.Run = &running[0]
			samples, _ := r.collection(ctx, loadSamples)
			cursor, err := samples.Find(ctx, bson.M{"run_id": bson.M{"$in": ids}, "time": window["time"]}, options.Find().SetSort(bson.D{{Key: "time", Value: 1}}))
			if err := all(ctx, cursor, err, &generated); err != nil {
				return nil, err
			}
		}
	}
	view.Points = points(view.From, view.To, step, servers, generated)
	view.Hosts = latestHosts(servers)
	return view, nil
}

// points adds up the samples by step.
func points(from, to time.Time, step time.Duration, servers []metrics.Sample, generated []RunSample) []Point {
	n := int(to.Sub(from)/step) + 1
	// A source is one server process, or one load generator, in one step.
	type source struct {
		seconds                                   float64
		requests, chats, failed, written, skipped float64
		memory, inFlight, goroutines, pending     float64
	}
	type bucket struct {
		servers       map[string]*source // by host and process
		latency       metrics.Latency
		cpu, hostCPU  []float64
		dropped       int64
		generators    map[string]*source // by run
		clientLatency metrics.Latency
		rate          []float64
	}
	buckets := make([]bucket, n)
	at := func(t time.Time) *bucket {
		i := int(t.Sub(from) / step)
		if i < 0 || i >= n {
			return nil
		}
		b := &buckets[i]
		if b.servers == nil {
			b.servers, b.generators, b.latency, b.clientLatency = map[string]*source{}, map[string]*source{}, metrics.Latency{}, metrics.Latency{}
		}
		return b
	}
	for _, s := range servers {
		b := at(s.Time)
		if b == nil || s.Seconds <= 0 {
			continue
		}
		key := s.Host + "/" + strconv.Itoa(s.PID)
		src := b.servers[key]
		if src == nil {
			src = &source{}
			b.servers[key] = src
		}
		src.seconds += s.Seconds
		src.requests += float64(s.Requests)
		src.chats += float64(s.Chats)
		src.failed += float64(s.ChatsFailed)
		src.written += float64(s.Spans.Exported)
		src.memory, src.inFlight, src.goroutines, src.pending = s.MemoryMB, float64(s.InFlight), float64(s.Goroutines), float64(s.Spans.Pending)
		b.latency.Add(s.Latency)
		b.dropped += s.Spans.Dropped
		if s.CPU != nil {
			b.cpu = append(b.cpu, *s.CPU)
		}
		if s.HostCPU != nil {
			b.hostCPU = append(b.hostCPU, *s.HostCPU)
		}
	}
	for _, s := range generated {
		b := at(s.Time)
		if b == nil || s.Seconds <= 0 {
			continue
		}
		src := b.generators[s.RunID]
		if src == nil {
			src = &source{}
			b.generators[s.RunID] = src
		}
		src.seconds += s.Seconds
		src.requests += float64(s.Sent)
		src.chats += float64(s.Answered)
		src.failed += float64(s.Failed)
		src.skipped += float64(s.Skipped)
		src.inFlight = float64(s.InFlight)
		b.rate = append(b.rate, s.Rate)
		b.clientLatency.Add(s.Latency)
	}

	sum := func(sources map[string]*source, value func(*source) float64) *float64 {
		if len(sources) == 0 {
			return nil
		}
		var total float64
		for _, src := range sources {
			total += value(src)
		}
		return &total
	}
	perMinute := func(count func(*source) float64) func(*source) float64 {
		return func(src *source) float64 { return count(src) / src.seconds * 60 }
	}
	highest := func(values []float64) *float64 {
		if len(values) == 0 {
			return nil
		}
		top := slices.Max(values)
		return &top
	}
	result := make([]Point, n)
	for i := range buckets {
		b := &buckets[i]
		p := &result[i]
		p.Time = from.Add(time.Duration(i) * step)
		if b.servers == nil {
			continue
		}
		p.Requests = sum(b.servers, perMinute(func(s *source) float64 { return s.requests }))
		p.Chats = sum(b.servers, perMinute(func(s *source) float64 { return s.chats }))
		p.ChatsFailed = sum(b.servers, perMinute(func(s *source) float64 { return s.failed }))
		p.SpansPerSecond = sum(b.servers, func(s *source) float64 { return s.written / s.seconds })
		p.MemoryMB = sum(b.servers, func(s *source) float64 { return s.memory })
		p.InFlight = sum(b.servers, func(s *source) float64 { return s.inFlight })
		p.Goroutines = sum(b.servers, func(s *source) float64 { return s.goroutines })
		p.SpansPending = sum(b.servers, func(s *source) float64 { return s.pending })
		if written := sum(b.servers, func(s *source) float64 { return s.written }); written != nil {
			p.spansWritten = int64(*written)
		}
		p.SpansDropped = b.dropped
		p.P50, p.P95, p.P99 = b.latency.Percentile(0.5), b.latency.Percentile(0.95), b.latency.Percentile(0.99)
		p.CPU, p.HostCPU = highest(b.cpu), highest(b.hostCPU)

		if len(b.generators) > 0 {
			p.Planned = highest(b.rate)
			*p.Planned *= 60
			p.Sent = sum(b.generators, perMinute(func(s *source) float64 { return s.requests }))
			p.Answered = sum(b.generators, perMinute(func(s *source) float64 { return s.chats }))
			p.Failed = sum(b.generators, perMinute(func(s *source) float64 { return s.failed }))
			p.Skipped = sum(b.generators, perMinute(func(s *source) float64 { return s.skipped }))
			p.ClientInFlight = sum(b.generators, func(s *source) float64 { return s.inFlight })
			p.ClientP95 = b.clientLatency.Percentile(0.95)
		}
	}
	return result
}

// latestHosts returns the last sample of each server that sent one in the last
// half minute.
func latestHosts(servers []metrics.Sample) []metrics.Sample {
	latest := map[string]metrics.Sample{}
	for _, s := range servers { // oldest first
		if time.Since(s.Time) < 30*time.Second {
			latest[s.Host] = s
		}
	}
	hosts := make([]metrics.Sample, 0, len(latest))
	for _, s := range latest {
		s.Latency = nil
		hosts = append(hosts, s)
	}
	slices.SortFunc(hosts, func(a, b metrics.Sample) int { return cmp.Compare(a.Host, b.Host) })
	return hosts
}

// unreachable turns the error of a server that doesn't answer into one that
// says what to do.
func unreachable(err error) error {
	if mongo.IsTimeout(err) || mongo.IsNetworkError(err) {
		return ErrUnreachable
	}
	return err
}
