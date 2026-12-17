// Package bootstrap configures the chatbot.
package bootstrap

import (
	"cmp"
	"context"
	"os"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/middleware"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/agent"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/commands"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/metrics"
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
	// Each server saves a sample of its requests, CPU and memory every five
	// seconds, for the Load test page.
	collector := metrics.NewCollector()
	collector.Spans = func(context.Context) llmtrace.Stats { return tracer.Stats() }
	collector.Save = func(ctx context.Context, s metrics.Sample) error {
		if reader.URL == "" { // tracing is off
			return nil
		}
		return reader.SaveSample(ctx, s)
	}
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
		// The health check answers before any middleware: on any host, as load
		// balancers and Kubernetes ask the pod's IP address, and uncounted.
		Routes: laravel.Routes{Bare: routes.Pages, API: routes.API, Health: "/healthz"},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Global.Prepend(collector) // first, so that it counts the time of all the others
			// On a public host the pages show every conversation, and each question
			// costs money at the model: CHATBOT_PASSWORD closes them all.
			if text := os.Getenv("CHATBOT_PASSWORD"); text != "" {
				m.Global.Append(newPassword(text))
			}
			// Outside local, Laravel answers only to the host in APP_URL. A server
			// reached by its IP address, as in a load test, names its hosts here.
			if hosts := os.Getenv("TRUSTED_HOSTS"); hosts != "" {
				m.Replace(middleware.TrustHosts{Hosts: strings.Split(hosts, ",")})
			}
			// Behind a load balancer, the visitor's address is in X-Forwarded-For,
			// which Laravel reads only from the proxies named here, such as 10.0.0.0/16.
			if proxies := os.Getenv("TRUSTED_PROXIES"); proxies != "" {
				m.Proxies = strings.Split(proxies, ",")
			}
		},
		Ticks: []laravel.Tick{{Name: "chatbot-metrics", Every: 5 * time.Second, Run: collector.Flush, RunOnShutdown: true,
			When: func(host laravel.Host) bool { return host.Kind == laravel.HostServer }}},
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
