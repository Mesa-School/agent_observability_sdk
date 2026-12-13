// Package bootstrap configures the demo.
package bootstrap

import (
	"cmp"
	"os"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/demo/agent"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/demo/commands"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/demo/routes"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/demo/traces"
)

// Options returns the demo's configuration.
func Options() laravel.Options {
	reader := &traces.Reader{}
	tracer := llmtrace.New(func(cfg *llmtrace.Config) {
		// Your own application would set these in .env.
		cfg.MongoURL = cmp.Or(cfg.MongoURL, "mongodb://127.0.0.1:27017")
		cfg.Project = "demo"
		cfg.CaptureContent = true
		reader.URL, reader.Database, reader.Collection = cfg.MongoURL, cfg.Database, cfg.Collection
	})
	var env *config.Env // nil reads the .env file beside go.mod, as in any Laravel application
	if dir := os.Getenv("DEMO_ENV_DIR"); dir != "" {
		env = config.ReadEnv(dir)
	}
	return laravel.Options{
		Env:      env,
		Packages: []laravel.Package{tracer},
		Services: func(env *config.Env, _ *laravel.App) any { return agent.New(env, reader) },
		Commands: []laravel.Command{&commands.Ask{}},
		Routes:   laravel.Routes{Bare: routes.Bare},
	}
}
