// Package services holds what the chatbot's routes share.
package services

import (
	"context"

	laravel "go.laravel.com"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/agent"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/traces"
)

// Services are built once, when the application starts.
type Services struct {
	Agent  *agent.Agent
	Traces *traces.Reader
}

// From returns the application's services.
func From(ctx context.Context) *Services { return laravel.ServicesOf[*Services](ctx) }
