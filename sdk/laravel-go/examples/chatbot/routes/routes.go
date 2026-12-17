// Package routes holds the chatbot's routes: one page, and the API behind it.
package routes

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/openai/openai-go/v4"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/agent"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/page"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/services"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/traces"
)

// replyTimeout leaves a slow model time for several steps.
const replyTimeout = 3 * time.Minute

// Pages registers the page. It needs no session, so it isn't a web route.
func Pages(route *routing.Router, _ *config.Config) {
	files := http.FileServerFS(page.Files)
	route.Handle("GET /", files) // index.html
	for _, name := range []string{"style.css", "charts.js", "dashboard.js", "load.js", "app.js"} {
		route.Handle("GET /"+name, files)
	}
}

// API registers what the page calls, under /api.
func API(route *routing.Router, _ *config.Config) {
	route.Get("/about", about)
	route.Timeout(replyTimeout).Post("/chat", chat)
	route.Get("/traces", listTraces)
	route.Get("/traces/{id}", showTrace)
	route.Get("/costs", showCosts)
	route.Get("/overview", showOverview)
	route.Get("/load", showLoad)
	route.Get("/load/runs", listRuns)
}

func about(r *web.Request) *web.Response {
	s := services.From(r)
	return web.JSON(map[string]any{"model": s.Agent.Model, "live": s.Agent.Live,
		"stored_in": s.Traces.Database + "." + s.Traces.Collection, "server": s.Traces.Server(), "project": s.Traces.Project})
}

type chatInput struct {
	Messages  []agent.Message `json:"messages"`
	UserID    string          `json:"user_id"`
	SessionID string          `json:"session_id"`
	// Client is what the browser tells about itself. See client in app.js.
	Client map[string]any `json:"client"`
}

func chat(r *web.Request) *web.Response {
	// Another website can make a browser send a form here, but not JSON. So this
	// keeps it from spending your OpenRouter credit.
	if !r.IsJSON() {
		return web.Abortf(http.StatusUnsupportedMediaType, "Send the chat as JSON.")
	}
	input, err := r.Bind[chatInput]()
	if err != nil {
		return web.Fail(err)
	}
	if n := len(input.Messages); n == 0 || strings.TrimSpace(input.Messages[n-1].Content) == "" {
		return web.Abortf(http.StatusUnprocessableEntity, "Write a message first.")
	}
	answer, traceID, err := services.From(r).Agent.Reply(r, input.Messages,
		llmtrace.Details{UserID: input.UserID, SessionID: input.SessionID, Tags: []string{"chatbot"}, Client: input.Client})
	if err != nil {
		// The page shows the reason. This is a demo: an application for others
		// would log the error and show a general message.
		message := err.Error()
		if refused, ok := errors.AsType[*openai.Error](err); ok && refused.Message != "" {
			message = fmt.Sprintf("%s (status %d)", refused.Message, refused.StatusCode) // the provider's own words
		}
		return web.JSON(map[string]any{"message": message, "trace_id": traceID}).WithStatus(http.StatusBadGateway)
	}
	return web.JSON(map[string]any{"answer": answer, "trace_id": traceID})
}

func listTraces(r *web.Request) *web.Response {
	query := r.URL.Query()
	found, err := services.From(r).Traces.Recent(r, query.Get("user_id"), query.Get("session_id"))
	if err != nil {
		return failed(err)
	}
	// Waiting counts the steps that are still on their way to MongoDB.
	return web.JSON(map[string]any{"traces": found, "waiting": llmtrace.From(r).Stats().Pending})
}

func showTrace(r *web.Request) *web.Response {
	trace, steps, err := services.From(r).Traces.Get(r, r.PathValue("id"))
	if err != nil {
		return failed(err)
	}
	// The trace is null until it has arrived in MongoDB. The page asks again.
	return web.JSON(map[string]any{"trace": trace, "steps": steps})
}

func showCosts(r *web.Request) *web.Response {
	input, err := r.Query[struct {
		Hours int `json:"hours"`
	}]()
	if err != nil {
		return web.Fail(err)
	}
	if input.Hours < 1 || input.Hours > 24*365 {
		return web.Abortf(http.StatusUnprocessableEntity, "hours must be between 1 and %d.", 24*365)
	}
	costs, err := services.From(r).Traces.Costs(r, input.Hours)
	if err != nil {
		return failed(err)
	}
	return web.JSON(costs)
}

func showOverview(r *web.Request) *web.Response {
	input, err := r.Query[struct {
		Hours int `json:"hours"`
	}]()
	if err != nil {
		return web.Fail(err)
	}
	if input.Hours < 1 || input.Hours > 24*90 {
		return web.Abortf(http.StatusUnprocessableEntity, "hours must be between 1 and %d.", 24*90)
	}
	overview, err := services.From(r).Traces.Overview(r, input.Hours)
	if err != nil {
		return failed(err)
	}
	return web.JSON(overview)
}

// showLoad returns a run, or the last minutes when no run is named.
func showLoad(r *web.Request) *web.Response {
	input, err := r.Query[struct {
		Run     string `json:"run"`
		Minutes int    `json:"minutes"`
	}]()
	if err != nil {
		return web.Fail(err)
	}
	if input.Run == "" && (input.Minutes < 5 || input.Minutes > 24*60) {
		return web.Abortf(http.StatusUnprocessableEntity, "minutes must be between 5 and %d.", 24*60)
	}
	load, err := services.From(r).Traces.Load(r, traces.LoadQuery{Run: input.Run, Minutes: input.Minutes})
	if err != nil {
		return failed(err)
	}
	if load == nil {
		return web.Abortf(http.StatusNotFound, "There is no load test %q.", input.Run)
	}
	return web.JSON(load)
}

func listRuns(r *web.Request) *web.Response {
	runs, err := services.From(r).Traces.Runs(r)
	if err != nil {
		return failed(err)
	}
	return web.JSON(map[string]any{"runs": runs})
}

// failed tells the page when MongoDB is down, which is easy to fix.
func failed(err error) *web.Response {
	if errors.Is(err, traces.ErrUnreachable) {
		return web.Abortf(http.StatusServiceUnavailable, "%s", err)
	}
	return web.Fail(err)
}
