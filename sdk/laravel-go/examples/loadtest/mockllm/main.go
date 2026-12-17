// Command mockllm is a simulated model for load tests. It answers the OpenAI
// chat completions API as OpenRouter does, in about the time a real model takes,
// and costs nothing. Point the chatbot at it:
//
//	OPENROUTER_BASE_URL=http://127.0.0.1:9100/v1 OPENROUTER_API_KEY=simulated
//
// Run it from the SDK's folder with make mockllm.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/agent"
)

func main() {
	addr := flag.String("addr", ":9100", "the address to listen on")
	think := flag.Duration("think", 700*time.Millisecond, "the usual time to choose a tool")
	write := flag.Duration("write", 1200*time.Millisecond, "the usual time to write an answer")
	spread := flag.Float64("spread", 0.35, "how far times stray from the usual: 0 never")
	failures := flag.Float64("failures", 0.002, "the share of calls that fail with status 503")
	flag.Parse()

	model := &agent.Simulated{Think: *think, Write: *write, Spread: *spread, Failures: *failures}
	mux := http.NewServeMux()
	mux.Handle("/", model)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(model.Counts())
	})
	server := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go report(ctx, model)
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()

	log.Printf("Simulated model on http://%s/v1: about %s to choose a tool, %s to answer, %.1f%% of calls fail. Press Ctrl+C to stop.",
		*addr, *think, *write, *failures*100)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// report says every ten seconds how busy the model was, while it is.
func report(ctx context.Context, model *agent.Simulated) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	last := model.Counts()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := model.Counts()
		if now.Calls != last.Calls || now.Waiting > 0 {
			log.Printf("%.0f calls a second, %d failed, %d in progress", float64(now.Calls-last.Calls)/10, now.Failed-last.Failed, now.Waiting)
		}
		last = now
	}
}
