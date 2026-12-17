package metrics

import (
	"context"
	"net/http"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"go.laravel.com/web"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
)

// ChatPath is the route whose times the collector measures.
const ChatPath = "/api/chat"

// A Collector is global middleware that counts every request, and measures how
// long each chat took. Its Flush saves a Sample of the time since the last one.
type Collector struct {
	// Save stores a sample. Flush does nothing while it is nil.
	Save func(ctx context.Context, s Sample) error
	// Spans returns what the tracer has done so far.
	Spans func(ctx context.Context) llmtrace.Stats

	requests, failed, chats, chatsFailed, inFlight atomic.Int64
	latency                                        Histogram

	mu   sync.Mutex
	last reading
}

// A reading is what Flush compares with the previous one.
type reading struct {
	at                       time.Time
	requests, failed         int64
	chats, chatsFailed       int64
	latency                  Latency
	spans                    llmtrace.Stats
	machine                  machine
	cpuTime                  time.Duration
	hostBusy, hostTotal      uint64
	knowsCPU, knowsHostUsage bool
}

// A Sample describes a few seconds of one process.
type Sample struct {
	Host string    `bson:"host" json:"host"`
	PID  int       `bson:"pid" json:"pid"`
	Time time.Time `bson:"time" json:"time"`
	// Seconds is how long the sample is.
	Seconds float64 `bson:"seconds" json:"seconds"`
	// Requests counts the requests that ended, and Failed those of them that
	// failed on the server: status 500 or above.
	Requests int64 `bson:"requests" json:"requests"`
	Failed   int64 `bson:"failed" json:"failed"`
	// Chats counts the chats that ended, ChatsFailed those that failed, and
	// Latency how long they took.
	Chats       int64   `bson:"chats" json:"chats"`
	ChatsFailed int64   `bson:"chats_failed" json:"chats_failed"`
	Latency     Latency `bson:"latency" json:"latency"`
	// InFlight is how many requests were in progress at the end.
	InFlight int64 `bson:"in_flight" json:"in_flight"`
	// CPU is the share of the machine that this process used, from 0 to 100,
	// and HostCPU the share that all processes did. Both are unknown outside
	// Linux.
	CPU     *float64 `bson:"cpu,omitempty" json:"cpu"`
	HostCPU *float64 `bson:"host_cpu,omitempty" json:"host_cpu"`
	Cores   int      `bson:"cores" json:"cores"`
	// MemoryMB is the memory this process holds, and HeapMB what Go's objects
	// take of it.
	MemoryMB   float64 `bson:"memory_mb" json:"memory_mb"`
	HeapMB     float64 `bson:"heap_mb" json:"heap_mb"`
	Goroutines int     `bson:"goroutines" json:"goroutines"`
	// Spans says what the tracer did with the spans during the sample, and how
	// many still waited to be written at its end.
	Spans SpanCounts `bson:"spans" json:"spans"`
}

// SpanCounts count spans.
type SpanCounts struct {
	Emitted  int64 `bson:"emitted" json:"emitted"`
	Exported int64 `bson:"exported" json:"exported"`
	Dropped  int64 `bson:"dropped" json:"dropped"`
	Pending  int64 `bson:"pending" json:"pending"`
}

// NewCollector returns a collector that counts from now.
func NewCollector() *Collector {
	c := &Collector{}
	c.last = c.read(time.Now(), llmtrace.Stats{})
	return c
}

// Handle counts a request.
func (c *Collector) Handle(r *web.Request, next web.Next) (response *web.Response) {
	start := time.Now()
	chat := r.Method == http.MethodPost && r.URL.Path == ChatPath
	c.inFlight.Add(1)
	defer func() { // also after a panic, which leaves response nil
		c.inFlight.Add(-1)
		failed := response == nil || response.Status >= http.StatusInternalServerError
		c.requests.Add(1)
		if failed {
			c.failed.Add(1)
		}
		if chat {
			c.latency.Observe(time.Since(start))
			c.chats.Add(1)
			if failed {
				c.chatsFailed.Add(1)
			}
		}
	}()
	return next(r)
}

// Flush saves a sample of the time since the last flush. Run it as a tick.
func (c *Collector) Flush(ctx context.Context) error {
	if c.Save == nil {
		return nil
	}
	var spans llmtrace.Stats
	if c.Spans != nil {
		spans = c.Spans(ctx)
	}
	c.mu.Lock()
	now := c.read(time.Now(), spans)
	sample := c.sample(c.last, now)
	c.last = now
	c.mu.Unlock()
	return c.Save(ctx, sample)
}

func (c *Collector) read(at time.Time, spans llmtrace.Stats) reading {
	r := reading{at: at, requests: c.requests.Load(), failed: c.failed.Load(), chats: c.chats.Load(), chatsFailed: c.chatsFailed.Load(),
		latency: c.latency.Counts(), spans: spans, machine: readMachine()}
	r.cpuTime, r.knowsCPU = processCPU()
	r.hostBusy, r.hostTotal, r.knowsHostUsage = hostCPU()
	return r
}

var hostname, _ = os.Hostname()

func (c *Collector) sample(before, now reading) Sample {
	seconds := now.at.Sub(before.at).Seconds()
	dropped := func(s llmtrace.Stats) int64 { return s.DroppedOverflow + s.DroppedFailed + s.DroppedClosed }
	s := Sample{Host: hostname, PID: os.Getpid(), Time: now.at.UTC(), Seconds: seconds,
		Requests: now.requests - before.requests, Failed: now.failed - before.failed,
		Chats: now.chats - before.chats, ChatsFailed: now.chatsFailed - before.chatsFailed, Latency: now.latency.Since(before.latency),
		InFlight: c.inFlight.Load(), Cores: runtime.NumCPU(), MemoryMB: now.machine.memoryMB, HeapMB: now.machine.heapMB,
		Goroutines: runtime.NumGoroutine(),
		Spans: SpanCounts{Emitted: now.spans.Emitted - before.spans.Emitted, Exported: now.spans.Exported - before.spans.Exported,
			Dropped: dropped(now.spans) - dropped(before.spans), Pending: now.spans.Pending}}
	if now.knowsCPU && before.knowsCPU && seconds > 0 {
		share := (now.cpuTime - before.cpuTime).Seconds() / seconds / float64(runtime.NumCPU()) * 100
		s.CPU = &share
	}
	if now.knowsHostUsage && before.knowsHostUsage && now.hostTotal > before.hostTotal {
		share := float64(now.hostBusy-before.hostBusy) / float64(now.hostTotal-before.hostTotal) * 100
		s.HostCPU = &share
	}
	return s
}

// A machine is what the process holds of memory.
type machine struct{ memoryMB, heapMB float64 }

func readMachine() machine {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	held := float64(m.Sys) / (1 << 20)
	if rss, ok := residentMB(); ok {
		held = rss
	}
	return machine{memoryMB: held, heapMB: float64(m.HeapAlloc) / (1 << 20)}
}
