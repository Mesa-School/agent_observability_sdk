// Command loadgen asks the chatbot many questions at a planned rate, and says
// how fast it answered. It keeps to the plan however slowly the chatbot
// answers, as real visitors do, so that a chatbot that can't keep up shows it in
// longer times and failures instead of in fewer questions.
//
//	go run ./examples/loadtest/loadgen -plan 1m:50,5m:500 -mongo mongodb://127.0.0.1:27017
//
// With -mongo, the run is saved where the chatbot's Load test page shows it.
// Run it from the SDK's folder with make load.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/metrics"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/traces"
)

// every is how often the load generator reports and saves a sample.
const every = 5 * time.Second

func main() {
	targets := flag.String("target", "http://127.0.0.1:8000", "the chatbot, or several separated by commas to share the questions")
	planText := flag.String("plan", "", "stages of time:rate, such as 1m:50,5m:500 to rise to 50 a second over a minute, then to 500 over five")
	rate := flag.Float64("rate", 20, "questions a second, when there is no -plan")
	last := flag.Duration("for", time.Minute, "how long to ask them, when there is no -plan")
	name := flag.String("name", "", "a name for the run on the Load test page")
	limit := flag.Int("max-waiting", 20000, "the most questions to wait for at once: more are counted as skipped")
	timeout := flag.Duration("timeout", time.Minute, "how long to wait for an answer")
	users := flag.Int("users", 50000, "how many different users ask")
	mongoURL := flag.String("mongo", os.Getenv("LOADGEN_MONGO_URL"), "the MongoDB to save the run in, the chatbot's own: LOADGEN_MONGO_URL")
	database := flag.String("database", cmp.Or(os.Getenv("LLMTRACE_DATABASE"), "llmtrace"), "the chatbot's database")
	flag.Parse()

	p := steady(*rate, *last)
	if *planText != "" {
		var err error
		if p, err = parsePlan(*planText); err != nil {
			log.Fatal(err)
		}
	}
	// The password comes from the environment only, so that it is in neither the shell's history nor the list of processes.
	g := &generator{plan: p, targets: strings.Split(*targets, ","), password: os.Getenv("LOADGEN_PASSWORD"), limit: int64(*limit), users: max(*users, 1), failures: map[string]int64{},
		client: newClient(*limit, *timeout)}
	run := &traces.Run{ID: runID(), Name: cmp.Or(*name, p.String()), Target: *targets, Plan: p.String(), PeakRate: p.Peak(), From: hostname(), Started: time.Now()}
	g.runID = run.ID

	var store *traces.Reader
	if *mongoURL != "" {
		store = &traces.Reader{URL: *mongoURL, Database: *database}
		defer store.Close(context.Background())
		if err := store.StartRun(context.Background(), run); err != nil {
			log.Fatalf("Can't save the run in MongoDB: %v", err)
		}
	}
	fmt.Printf("Asking %s: %s, up to %s a second, for %s. Run %s", *targets, p, strconv.FormatFloat(p.Peak(), 'f', -1, 64), p.Duration(), run.ID)
	if store != nil {
		fmt.Printf(", saved in %s.", *database)
	}
	fmt.Println()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	run.Status = "finished"
	if !g.run(ctx, store) {
		run.Status = "stopped"
	}
	ended := time.Now()
	run.Ended = &ended
	run.Summary = g.summary()
	if store != nil {
		saving, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := store.FinishRun(saving, run); err != nil {
			log.Printf("Can't save the end of the run in MongoDB: %v", err)
		}
	}
	printSummary(run, *limit)
}

// A generator asks the questions and counts what happened.
type generator struct {
	plan     plan
	targets  []string
	password string // the chatbot's CHATBOT_PASSWORD, if it has one
	limit    int64
	users    int
	runID    string
	client   *http.Client

	sent, answered, failed, skipped, waiting atomic.Int64
	latency                                  metrics.Histogram

	told     sync.Map // the statuses whose first answer was printed
	mu       sync.Mutex
	failures map[string]int64
	samples  []traces.RunSample
}

func newClient(limit int, timeout time.Duration) *http.Client {
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConnsPerHost: limit,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}
	return &http.Client{Transport: transport, Timeout: timeout}
}

// run asks questions until the plan ends, and then waits for the last answers.
// It returns false when it was stopped first.
func (g *generator) run(ctx context.Context, store *traces.Reader) bool {
	start := time.Now()
	end := start.Add(g.plan.Duration())
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	reports := time.NewTicker(every)
	defer reports.Stop()
	last := g.reading(start)
	printHeader()

	launched, completed := int64(0), true
	for now := start; now.Before(end); {
		select {
		case <-ctx.Done():
			completed = false
			end = now
			continue
		case now = <-ticker.C:
		case now = <-reports.C:
			last = g.report(ctx, store, last, now, start)
		}
		at := now
		if at.After(end) {
			at = end
		}
		due := int64(g.plan.SentBy(at.Sub(start)))
		for ; launched < due; launched++ {
			if g.waiting.Load() >= g.limit {
				g.skipped.Add(1)
				continue
			}
			g.waiting.Add(1)
			go g.ask(launched)
		}
	}

	// The plan is over. Wait for the answers to what was sent, unless stopped.
	for completed && g.waiting.Load() > 0 {
		select {
		case <-ctx.Done():
			completed = false
		case now := <-reports.C:
			last = g.report(ctx, store, last, now, start)
		case <-ticker.C:
		}
	}
	if waiting := g.waiting.Load(); waiting > 0 {
		fmt.Printf("Stopped with %d questions still waiting for an answer.\n", waiting)
	}
	g.report(context.Background(), store, last, time.Now(), start)
	return completed
}

// ask asks one question, as user n.
func (g *generator) ask(n int64) {
	defer g.waiting.Add(-1)
	user := rand.IntN(g.users)
	who := pick(devices, func(d device) int { return d.weight })
	where := pick(places, func(p place) int { return p.weight })
	client := map[string]any{"timezone": where.timezone}
	for k, v := range who.client {
		client[k] = v
	}
	if who.client == nil {
		client = nil // curl sends nothing about itself
	}
	body, _ := json.Marshal(map[string]any{
		"messages":   []map[string]string{{"role": "user", "content": question()}},
		"user_id":    fmt.Sprintf("load-user-%d", user),
		"session_id": fmt.Sprintf("%s-%d", g.runID, user),
		"client":     client,
	})
	target := g.targets[n%int64(len(g.targets))]
	req, err := http.NewRequest(http.MethodPost, strings.TrimSuffix(target, "/")+"/api/chat", bytes.NewReader(body))
	if err != nil {
		g.fail("connection")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", who.userAgent)
	req.Header.Set("Accept-Language", where.language)
	req.Header.Set("CF-IPCountry", where.country)
	req.Header.Set("X-Load-Test", g.runID)
	if g.password != "" {
		req.SetBasicAuth("loadgen", g.password)
	}

	g.sent.Add(1)
	start := time.Now()
	resp, err := g.client.Do(req)
	if err != nil {
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			g.fail("timeout")
		} else {
			g.fail("connection")
		}
		return
	}
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	io.Copy(io.Discard, resp.Body) // so that the connection is used again
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		status := strconv.Itoa(resp.StatusCode)
		if _, seen := g.told.LoadOrStore(status, true); !seen {
			log.Printf("The first answer with status %s said: %s", status, bytes.TrimSpace(said[:min(len(said), 300)]))
		}
		g.fail(status)
		return
	}
	g.latency.Observe(time.Since(start))
	g.answered.Add(1)
}

func (g *generator) fail(reason string) {
	g.failed.Add(1)
	g.mu.Lock()
	g.failures[reason]++
	g.mu.Unlock()
}

// A reading is the counts at one time.
type reading struct {
	at                              time.Time
	sent, answered, failed, skipped int64
	latency                         metrics.Latency
}

func (g *generator) reading(at time.Time) reading {
	return reading{at: at, sent: g.sent.Load(), answered: g.answered.Load(), failed: g.failed.Load(), skipped: g.skipped.Load(),
		latency: g.latency.Counts()}
}

// report prints and saves what happened since the last reading.
func (g *generator) report(ctx context.Context, store *traces.Reader, last reading, now time.Time, start time.Time) reading {
	r := g.reading(now)
	seconds := now.Sub(last.at).Seconds()
	if seconds <= 0 {
		return last
	}
	s := traces.RunSample{RunID: g.runID, Time: now.UTC(), Seconds: seconds, Rate: g.plan.RateAt(now.Sub(start)),
		Sent: r.sent - last.sent, Answered: r.answered - last.answered, Failed: r.failed - last.failed, Skipped: r.skipped - last.skipped,
		InFlight: g.waiting.Load(), Latency: r.latency.Since(last.latency)}
	g.mu.Lock()
	g.samples = append(g.samples, s)
	g.mu.Unlock()
	printSample(now.Sub(start), s)
	if store != nil {
		saving, cancel := context.WithTimeout(ctx, 3*time.Second)
		if err := store.SaveRunSample(saving, s); err != nil && ctx.Err() == nil {
			log.Printf("Can't save a sample in MongoDB: %v", err)
		}
		cancel()
	}
	return r
}

func (g *generator) summary() *traces.RunSummary {
	all := g.latency.Counts()
	s := &traces.RunSummary{Sent: g.sent.Load(), Answered: g.answered.Load(), Failed: g.failed.Load(), Skipped: g.skipped.Load(),
		P50: all.Percentile(0.5), P95: all.Percentile(0.95), P99: all.Percentile(0.99)}
	g.mu.Lock()
	defer g.mu.Unlock()
	s.Failures = g.failures
	// The most answers in any minute: a sliding window over the samples.
	for i := range g.samples {
		var answered int64
		var seconds float64
		for j := i; j < len(g.samples) && seconds < 60; j++ {
			answered += g.samples[j].Answered
			seconds += g.samples[j].Seconds
		}
		if seconds >= 55 {
			s.BestMinute = max(s.BestMinute, int64(float64(answered)*60/seconds))
		}
	}
	if s.BestMinute == 0 && len(g.samples) > 0 { // a run under a minute
		var seconds float64
		for _, sample := range g.samples {
			seconds += sample.Seconds
		}
		s.BestMinute = int64(float64(s.Answered) * 60 / seconds)
	}
	return s
}

func printHeader() {
	fmt.Printf("%7s %9s %9s %10s %8s %8s %8s %9s %9s %9s\n", "time", "planned/s", "sent/s", "answered/s", "failed", "skipped", "waiting", "p50", "p95", "p99")
}

func printSample(at time.Duration, s traces.RunSample) {
	fmt.Printf("%7s %9.1f %9.1f %10.1f %8d %8d %8d %9s %9s %9s\n", clock(at), s.Rate, float64(s.Sent)/s.Seconds, float64(s.Answered)/s.Seconds,
		s.Failed, s.Skipped, s.InFlight, ms(s.Latency.Percentile(0.5)), ms(s.Latency.Percentile(0.95)), ms(s.Latency.Percentile(0.99)))
}

func printSummary(run *traces.Run, limit int) {
	s := run.Summary
	took := run.Ended.Sub(run.Started)
	fmt.Printf("\nRun %s %s after %s.\n", run.ID, run.Status, took.Round(time.Second))
	fmt.Printf("  Sent      %d questions, %.0f a minute on average\n", s.Sent, float64(s.Sent)/took.Minutes())
	fmt.Printf("  Answered  %d, at best %d in a minute\n", s.Answered, s.BestMinute)
	if s.Failed > 0 {
		reasons := make([]string, 0, len(s.Failures))
		for reason, n := range s.Failures {
			reasons = append(reasons, fmt.Sprintf("%s: %d", reason, n))
		}
		slices.Sort(reasons)
		fmt.Printf("  Failed    %d (%.2f%%): %s\n", s.Failed, float64(s.Failed)/float64(max(s.Sent, 1))*100, strings.Join(reasons, ", "))
	}
	if s.Skipped > 0 {
		fmt.Printf("  Skipped   %d, because %d were waiting for an answer already: raise -max-waiting\n", s.Skipped, limit)
	}
	fmt.Printf("  Answers took %s at the median, %s for 95%% and %s for 99%%\n", ms(s.P50), ms(s.P95), ms(s.P99))
	if s.PeakCPU != nil {
		fmt.Printf("  The busiest server used %.0f%% of its CPU at most. It wrote %d spans and dropped %d\n", *s.PeakCPU, s.SpansWritten, s.SpansDropped)
	}
}

func clock(d time.Duration) string {
	d = d.Round(time.Second)
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

func ms(v *float64) string {
	switch {
	case v == nil:
		return "-"
	case *v >= 10000:
		return fmt.Sprintf("%.1f s", *v/1000)
	case *v >= 1000:
		return fmt.Sprintf("%.2f s", *v/1000)
	}
	return fmt.Sprintf("%.0f ms", *v)
}

func runID() string {
	return time.Now().UTC().Format("20060102-150405") + "-" + strconv.FormatUint(rand.Uint64N(1<<20), 36)
}

func hostname() string {
	name, _ := os.Hostname()
	return name
}
