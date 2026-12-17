package main

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAPlanIsReadFromItsStages(t *testing.T) {
	p, err := parsePlan("1m:50, 5m:500,90s:500")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.String(); got != "1m:50,5m:500,90s:500" {
		t.Errorf("the plan reads back as %q", got)
	}
	if p.Duration() != 7*time.Minute+30*time.Second || p.Peak() != 500 {
		t.Errorf("duration %s, peak %v", p.Duration(), p.Peak())
	}
	for _, bad := range []string{"", "1m", "1m:", "fast:50", "1m:-5", "0s:10", "1m:50,"} {
		if _, err := parsePlan(bad); err == nil {
			t.Errorf("%q was read as a plan", bad)
		}
	}
}

func TestAPlanRisesInAStraightLine(t *testing.T) {
	p, _ := parsePlan("10s:10,10s:10,10s:0")
	for at, want := range map[time.Duration]float64{0: 0, 5 * time.Second: 5, 10 * time.Second: 10, 15 * time.Second: 10, 25 * time.Second: 5, time.Minute: 0} {
		if got := p.RateAt(at); math.Abs(got-want) > 1e-9 {
			t.Errorf("the rate at %s is %v, want %v", at, got, want)
		}
	}
	// What was sent is the area under the rate.
	for at, want := range map[time.Duration]float64{10 * time.Second: 50, 20 * time.Second: 150, 30 * time.Second: 200, time.Hour: 200} {
		if got := p.SentBy(at); math.Abs(got-want) > 1e-9 {
			t.Errorf("sent by %s is %v, want %v", at, got, want)
		}
	}
}

func TestASteadyPlanRisesQuicklyAndStays(t *testing.T) {
	p := steady(20, time.Minute)
	if p.Duration() != time.Minute || p.Peak() != 20 || p.RateAt(30*time.Second) != 20 {
		t.Errorf("got %s", p)
	}
}

func TestTheGeneratorKeepsToThePlanAndCountsWhatFailed(t *testing.T) {
	var asked atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := asked.Add(1)
		if r.URL.Path != "/api/chat" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("User-Agent") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if n%5 == 0 {
			http.Error(w, `{"message": "the model failed"}`, http.StatusBadGateway)
			return
		}
		time.Sleep(20 * time.Millisecond)
		w.Write([]byte(`{"answer": "4"}`))
	}))
	defer server.Close()

	p, _ := parsePlan("1s:40,1s:40") // 20 in the first second, 40 in the next
	g := &generator{plan: p, targets: []string{server.URL}, limit: 1000, users: 10, runID: "test", failures: map[string]int64{},
		client: newClient(1000, 5*time.Second)}
	if !g.run(context.Background(), nil) {
		t.Fatal("the run was stopped")
	}
	s := g.summary()
	if s.Sent != 60 || s.Answered+s.Failed != 60 {
		t.Errorf("sent %d, answered %d, failed %d: want 60 sent and all of them back", s.Sent, s.Answered, s.Failed)
	}
	if s.Failures["502"] != s.Failed || s.Failed < 10 {
		t.Errorf("failures are %v, want about one in five as 502", s.Failures)
	}
	if s.P50 == nil || *s.P50 < 15 {
		t.Errorf("the median is %v ms, want about 20", s.P50)
	}
}

// A chatbot on a public host asks for its password (CHATBOT_PASSWORD).
func TestTheGeneratorSendsThePasswordWithEveryQuestion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, password, _ := r.BasicAuth(); password != "open sesame" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"answer": "4"}`))
	}))
	defer server.Close()

	p, _ := parsePlan("500ms:20")
	g := &generator{plan: p, targets: []string{server.URL}, password: "open sesame", limit: 100, users: 1, runID: "test",
		failures: map[string]int64{}, client: newClient(100, 5*time.Second)}
	g.run(context.Background(), nil)
	if s := g.summary(); s.Sent == 0 || s.Failed != 0 {
		t.Errorf("sent %d, failed %v: want every question answered", s.Sent, s.Failures)
	}
}

func TestTheGeneratorSkipsWhatItCantWaitFor(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer server.Close()
	defer close(release)

	p, _ := parsePlan("500ms:40")
	g := &generator{plan: p, targets: []string{server.URL}, limit: 3, users: 1, runID: "test", failures: map[string]int64{},
		client: newClient(3, 200*time.Millisecond)}
	g.run(context.Background(), nil)
	if s := g.summary(); s.Skipped == 0 || s.Failures["timeout"] == 0 || s.Sent > 3+s.Failures["timeout"] {
		t.Errorf("got %+v, want some skipped and the rest timed out", s)
	}
}

func TestQuestionsVary(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		q := question()
		if strings.TrimSpace(q) == "" {
			t.Fatal("an empty question")
		}
		seen[q] = true
	}
	if len(seen) < 50 {
		t.Errorf("only %d different questions in 200", len(seen))
	}
}
