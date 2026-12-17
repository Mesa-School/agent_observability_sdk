package tests

import (
	"net/http"
	"testing"
	"time"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/metrics"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/services"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/traces"
)

const (
	pixel  = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36"
	iphone = "Mozilla/5.0 (iPhone; CPU iPhone OS 26_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.2 Mobile/15E148 Safari/604.1"
	laptop = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36"
)

func TestTheDashboardAddsUpWhoAskedFromWhereAndHowFast(t *testing.T) {
	client, _ := newChatbot(t, nil)
	empty := client.GetJSON("/api/overview?hours=24").AssertOK().AssertJSONPath("turns", 0)
	for _, part := range []string{"series", "devices", "systems", "browsers", "countries", "models", "tools", "users", "failures"} {
		empty.AssertJSONPathWhere(part, func(v any) bool { _, isList := v.([]any); return isList }) // [], never null
	}
	for _, asked := range []struct{ agent, country, user, question string }{
		{pixel, "IN", "asha", "1 + 1"}, {pixel, "IN", "asha", "what is 18% of 2,450?"}, {iphone, "AE", "ben", "what time is it?"}, {laptop, "GB", "chen", "2 * 3"},
	} {
		client.WithHeader("User-Agent", asked.agent).WithHeader("CF-IPCountry", asked.country).
			PostJSON("/api/chat", map[string]any{"messages": []message{{"role": "user", "content": asked.question}}, "user_id": asked.user}).AssertOK()
	}
	flush(t, client)
	client.GetJSON("/api/overview?hours=24").AssertOK().
		AssertJSONPath("turns", 4).
		AssertJSONPath("llm_calls", 8).
		AssertJSONPath("step_minutes", 15).
		AssertJSONCount("series", 1).
		AssertJSONPath("series.0.turns", 4).
		AssertJSONPath("series.0.failed", 0).
		AssertJSONPathWhere("answer_ms.p50", func(ms float64) bool { return ms >= 300 }). // two calls of the stand-in
		AssertJSONPath("devices.0.key", "mobile").
		AssertJSONPath("devices.0.turns", 3).
		AssertJSONPath("devices.1.key", "desktop").
		AssertJSONPath("countries.0.key", "IN").
		AssertJSONPath("countries.0.turns", 2).
		AssertJSONPath("systems.0.key", "Android").
		AssertJSONPath("browsers.0.key", "Chrome").
		AssertJSONPath("browsers.0.turns", 3).
		AssertJSONPath("tools.0.name", "calculator").
		AssertJSONPath("tools.0.calls", 3).
		AssertJSONPath("models.0.key", "gpt-6.2-sol").
		AssertJSONPath("users.0.key", "asha").
		AssertJSONPath("users.0.turns", 2).
		AssertJSONCount("failures", 0)
	client.GetJSON("/api/overview?hours=0").AssertStatus(http.StatusUnprocessableEntity)
}

func TestEachServerSavesASampleOfItsRequestsForTheLoadTestPage(t *testing.T) {
	client, _ := newChatbot(t, nil)
	ask(client, "asha", "chat-1", message{"role": "user", "content": "1 + 1"}).AssertOK()
	ask(client, "asha", "chat-1", message{"role": "user", "content": "2 + 2"}).AssertOK()
	client.GetJSON("/api/costs?hours=1").AssertOK()
	flush(t, client)
	if err := client.Tick("chatbot-metrics"); err != nil {
		t.Fatal(err)
	}
	client.GetJSON("/api/load?minutes=15").AssertOK().
		AssertJSONCount("hosts", 1).
		AssertJSONPath("hosts.0.chats", 2).
		AssertJSONPath("hosts.0.requests", 3).
		AssertJSONPath("hosts.0.chats_failed", 0).
		AssertJSONPath("hosts.0.spans.exported", 8).
		AssertJSONPathWhere("hosts.0.goroutines", func(n float64) bool { return n > 0 }).
		AssertJSONPathWhere("hosts.0.memory_mb", func(mb float64) bool { return mb > 0 }).
		AssertJSONPath("step_seconds", 10).
		AssertJSONPath("run", nil)
	client.GetJSON("/api/load?minutes=1").AssertStatus(http.StatusUnprocessableEntity)
}

func TestALoadTestRunIsStoredWithWhatTheServersSaw(t *testing.T) {
	client, _ := newChatbot(t, nil)
	store := services.From(client.Context()).Traces
	client.GetJSON("/api/load/runs").AssertOK().AssertJSONCount("runs", 0)

	start := time.Now().Add(-50 * time.Second) // a run is lost after a minute without a sample
	run := &traces.Run{ID: "run-1", Name: "steady 20", Target: "http://app:8000", Plan: "1m:20", PeakRate: 20, From: "driver", Started: start}
	if err := store.StartRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	client.GetJSON("/api/load/runs").AssertOK().AssertJSONPath("runs.0.status", "running")

	var latency metrics.Histogram
	for range 100 {
		latency.Observe(1900 * time.Millisecond)
	}
	cpu := 42.0
	for i, at := range []time.Time{start.Add(20 * time.Second), start.Add(40 * time.Second)} {
		if err := store.SaveRunSample(t.Context(), traces.RunSample{RunID: run.ID, Time: at, Seconds: 20, Rate: 20, Sent: 400, Answered: 400 - int64(i), Failed: int64(i),
			InFlight: 38, Latency: latency.Counts()}); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveSample(t.Context(), metrics.Sample{Host: "app", PID: 1, Time: at, Seconds: 20, Requests: 400, Chats: 400, Latency: latency.Counts(),
			CPU: &cpu, Spans: metrics.SpanCounts{Exported: 1600, Dropped: int64(i)}}); err != nil {
			t.Fatal(err)
		}
	}
	ended := start.Add(time.Minute)
	run.Ended, run.Status = &ended, "finished"
	run.Summary = &traces.RunSummary{Sent: 800, Answered: 799, Failed: 1, Failures: map[string]int64{"502": 1}, BestMinute: 799}
	if err := store.FinishRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}

	client.GetJSON("/api/load/runs").AssertOK().
		AssertJSONPath("runs.0.id", "run-1").
		AssertJSONPath("runs.0.status", "finished").
		AssertJSONPath("runs.0.summary.best_minute", 799).
		AssertJSONPath("runs.0.summary.peak_cpu", 42).
		AssertJSONPath("runs.0.summary.spans_written", 3200).
		AssertJSONPath("runs.0.summary.spans_dropped", 1)
	client.GetJSON("/api/load?run=run-1").AssertOK().
		AssertJSONPath("run.name", "steady 20").
		AssertJSONPathWhere("points", func(points []any) bool {
			var sent, chats float64
			for _, p := range points {
				p := p.(map[string]any)
				if v, ok := p["sent"].(float64); ok {
					sent = v
				}
				if v, ok := p["chats"].(float64); ok {
					chats = v
				}
			}
			return sent == 1200 && chats == 1200 // 400 in 20 seconds is 1,200 a minute
		})
	client.GetJSON("/api/load?run=not-there").AssertStatus(http.StatusNotFound)
}

func TestARunWhoseLoadGeneratorWentAwayIsShownAsLost(t *testing.T) {
	client, _ := newChatbot(t, nil)
	store := services.From(client.Context()).Traces
	if err := store.StartRun(t.Context(), &traces.Run{ID: "run-2", Name: "gone", Started: time.Now().Add(-10 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	client.GetJSON("/api/load/runs").AssertOK().AssertJSONPath("runs.0.status", "lost")
}
