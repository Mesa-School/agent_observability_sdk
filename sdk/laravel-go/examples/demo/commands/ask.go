// Package commands holds the demo's console commands.
package commands

import (
	"context"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/console"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/demo/agent"
)

// Ask asks the agent a question and prints the trace it left in MongoDB.
type Ask struct{}

func (*Ask) Name() string        { return "demo:ask" }
func (*Ask) Description() string { return "Ask the support agent something, and show the trace" }

// Arguments lets the question be given without quotes.
func (*Ask) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "question", Description: "What to ask", Many: true}}
}

func (*Ask) Run(ctx context.Context, c *console.Console) error {
	text, err := agent.From(ctx).AnswerWithTrace(ctx, strings.Join(c.Args, " "))
	if err != nil {
		return err
	}
	c.Line(text)
	return nil
}
