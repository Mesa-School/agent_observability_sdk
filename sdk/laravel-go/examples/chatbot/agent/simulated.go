package agent

import (
	"cmp"
	"encoding/json"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// Simulated is a model for load tests. It answers the OpenAI chat completions
// API over HTTP as OpenRouter does, chooses tools as the stand-in does, and
// takes about as long as a real model, so a test of a million questions costs
// nothing. Run it with go run ./examples/loadtest/mockllm, and point
// OPENROUTER_BASE_URL at it.
type Simulated struct {
	// Think is the usual time to choose a tool, and Write the usual time to
	// write an answer.
	Think, Write time.Duration
	// Spread is how far a time strays from the usual one. At 0.35, one call in
	// twenty takes 1.8 times as long or more.
	Spread float64
	// Failures is the share of calls that fail, as some do at a busy provider.
	Failures float64

	calls, failed, waiting atomic.Int64
}

// Pricing like a fast model's: dollars per token read and written.
const (
	inputPrice  = 0.30 / 1e6
	outputPrice = 2.50 / 1e6
	// What the system prompt and the tools add to each call.
	promptTokens = 420
)

// SimulatedCounts says how many calls a Simulated model has answered.
type SimulatedCounts struct {
	Calls   int64 `json:"calls"`
	Failed  int64 `json:"failed"`
	Waiting int64 `json:"waiting"`
}

// Counts returns the counts so far.
func (s *Simulated) Counts() SimulatedCounts {
	return SimulatedCounts{Calls: s.calls.Load(), Failed: s.failed.Load(), Waiting: s.waiting.Load()}
}

func (s *Simulated) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.NotFound(w, r)
		return
	}
	var chat chatRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&chat); err != nil || len(chat.Messages) == 0 {
		providerError(w, http.StatusBadRequest, "Send a chat with at least one message.")
		return
	}
	s.calls.Add(1)
	message, toolCall := chat.reply("This is a simulated model. Here is what its tool found:")
	usual := s.Write
	if toolCall {
		usual = s.Think
	}

	s.waiting.Add(1)
	timer := time.NewTimer(s.wait(usual))
	select {
	case <-timer.C:
	case <-r.Context().Done(): // the caller gave up
		timer.Stop()
		s.waiting.Add(-1)
		return
	}
	s.waiting.Add(-1)

	if rand.Float64() < s.Failures {
		s.failed.Add(1)
		providerError(w, http.StatusServiceUnavailable, "The simulated provider is overloaded. Try again.")
		return
	}
	read := promptTokens
	for _, m := range chat.Messages {
		read += len(m.Content)/4 + 4
	}
	wrote := 12 + rand.IntN(20)
	if !toolCall {
		wrote = 40 + rand.IntN(160)
	}
	body, err := completion(cmp.Or(chat.Model, "simulated"), message, toolCall, map[string]any{"prompt_tokens": read, "completion_tokens": wrote,
		"total_tokens": read + wrote, "cost": float64(read)*inputPrice + float64(wrote)*outputPrice})
	if err != nil {
		providerError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(body)
}

// wait returns a time around usual. Times spread as a model's do: most are
// close to it, and a few are several times as long.
func (s *Simulated) wait(usual time.Duration) time.Duration {
	factor := math.Exp(s.Spread * rand.NormFloat64())
	return time.Duration(float64(usual) * min(factor, 20))
}

// providerError answers as OpenRouter does when a call fails.
func providerError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": message, "code": status}})
}
