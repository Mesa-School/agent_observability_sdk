// Package routes holds the demo's routes.
package routes

import (
	"net/http"

	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/demo/agent"
)

type ask struct {
	Question string `json:"q"`
}

// Bare registers the demo's one page. It needs no session, so it isn't a web route.
func Bare(route *routing.Router, _ *config.Config) {
	route.Get("/", func(r *web.Request) *web.Response {
		query, err := r.Query[ask]()
		if err != nil {
			return web.Fail(err)
		}
		text, err := agent.From(r).AnswerWithTrace(r, query.Question)
		if err != nil {
			return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
		}
		return web.Text(text + "\n\nAsk something else by adding ?q=your+question to the address.\n")
	})
}
