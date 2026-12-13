// Package bootstrap configures the chatbot.
package bootstrap

import (
	"cmp"
	"os"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/agent"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/commands"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/routes"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/services"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/traces"
)

// Options returns the chatbot's configuration.
func Options() laravel.Options {
	reader := &traces.Reader{}
	tracer := llmtrace.New(func(cfg *llmtrace.Config) {
		// Your own application would set the first three in .env.
		cfg.MongoURL = cmp.Or(cfg.MongoURL, "mongodb://127.0.0.1:27017")
		cfg.Project = "laravel-chatbot" // the Python chatbot is "chatbot"
		cfg.CaptureContent = true       // so that the Traces page can show questions and answers
		cfg.FlushInterval = 500 * time.Millisecond
		reader.URL, reader.Database, reader.Collection, reader.Project = cfg.MongoURL, cfg.Database, cfg.Collection, cfg.Project
	})
	var env *config.Env // nil reads the .env file beside go.mod, as in any Laravel application
	if dir := os.Getenv("CHATBOT_ENV_DIR"); dir != "" {
		env = repositoryEnv(dir)
	}
	return laravel.Options{
		Env:      env,
		Packages: []laravel.Package{tracer},
		Services: func(env *config.Env, _ *laravel.App) any {
			return &services.Services{Agent: agent.New(env), Traces: reader}
		},
		Commands: []laravel.Command{&commands.Logs{}},
		Routes:   laravel.Routes{Bare: routes.Pages, API: routes.API},
	}
}

// repositoryEnv reads the .env that the Python chatbot uses too. Both write to
// the same MongoDB, unless LLMTRACE_MONGO_URL names another one.
func repositoryEnv(dir string) *config.Env {
	env := config.ReadEnv(dir)
	url := env.String("MONGO_CONNECTION_STRING", "")
	if url == "" || env.String("LLMTRACE_MONGO_URL", "") != "" {
		return env
	}
	return env.With(map[string]string{
		"LLMTRACE_MONGO_URL": url,
		"LLMTRACE_DATABASE":  env.String("LLMTRACE_DATABASE", env.String("MONGO_DATABASE", "agent_observability")),
	})
}
