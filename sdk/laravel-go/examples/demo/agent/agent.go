// Package agent holds the demo's support agent.
package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	laravel "go.laravel.com"
	"go.laravel.com/config"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/demo/traces"
)

// maxRounds keeps a confused model from calling tools forever.
const maxRounds = 5

// An Agent answers questions about orders.
type Agent struct {
	llm    openai.Client
	model  string
	traces *traces.Reader
	err    error // why it can't answer
}

// New returns an agent that talks to a stand-in for a model, or with
// DEMO_LIVE=true to a real one on OpenRouter.
func New(env *config.Env, reader *traces.Reader) *Agent {
	a := &Agent{model: "gpt-6.2-sol", traces: reader}
	options := []option.RequestOption{
		option.WithMiddleware(llmtrace.Middleware), // records every call
		option.WithBaseURL("https://stand-in.invalid/v1"), option.WithAPIKey("none"),
		option.WithHTTPClient(&http.Client{Transport: standIn{}}),
	}
	if env.Bool("DEMO_LIVE", false) {
		key := env.String("OPENROUTER_API_KEY", "")
		if key == "" {
			a.err = errors.New("set OPENROUTER_API_KEY to use a real model")
		}
		a.model = env.String("OPENROUTER_MODEL", "google/gemini-3.7-flash")
		options = []option.RequestOption{
			option.WithMiddleware(llmtrace.Middleware), option.WithAPIKey(key),
			option.WithBaseURL(env.String("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1")),
		}
	}
	a.llm = openai.NewClient(options...)
	return a
}

// From returns the application's agent.
func From(ctx context.Context) *Agent { return laravel.ServicesOf[*Agent](ctx) }

// AnswerWithTrace answers a question, and describes the trace that did.
func (a *Agent) AnswerWithTrace(ctx context.Context, question string) (string, error) {
	if a.err != nil {
		return "", a.err
	}
	if err := a.traces.Ping(ctx); err != nil {
		return "", err
	}
	question = cmp.Or(question, "Where is my order 4821?")
	// Every span started with this ctx says whom it was for.
	ctx = llmtrace.With(ctx, llmtrace.Details{UserID: "u_1", SessionID: "demo", Tags: []string{"demo"}})

	var traceID string
	answer, err := llmtrace.Trace(ctx, "answer", llmtrace.TypeAgent, func(ctx context.Context, span *llmtrace.Span) (string, error) {
		traceID = span.TraceID()
		span.SetInput(question)
		return a.answer(ctx, question)
	})
	if err != nil {
		return "", err
	}
	// Only because the demo reads the trace back right away. Your own code
	// never has to wait for it to be written.
	if err := llmtrace.From(ctx).Flush(ctx); err != nil {
		return "", err
	}
	trace, err := a.traces.Describe(ctx, traceID)
	return fmt.Sprintf("Question: %s\nAnswer:   %s\n\n%s", question, answer, trace), err
}

// answer lets the model call tools until it has an answer.
func (a *Agent) answer(ctx context.Context, question string) (string, error) {
	params := openai.ChatCompletionNewParams{
		Model: a.model,
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.SystemMessage("You are the support agent of a shop. Look orders up with find_order. Answer in one sentence."),
			openai.UserMessage(question),
		},
		Tools: []openai.ChatCompletionToolUnionParam{openai.ChatCompletionFunctionTool(openai.FunctionDefinitionParam{
			Name: "find_order", Description: openai.String("Look up an order by its number"),
			Parameters: openai.FunctionParameters{"type": "object", "required": []string{"number"},
				"properties": map[string]any{"number": map[string]any{"type": "integer"}}},
		})},
	}
	for range maxRounds {
		reply, err := a.llm.Chat.Completions.New(ctx, params)
		if err != nil {
			return "", err
		}
		if len(reply.Choices) == 0 {
			return "", errors.New("the model sent an empty reply")
		}
		message := reply.Choices[0].Message
		if len(message.ToolCalls) == 0 {
			return message.Content, nil
		}
		params.Messages = append(params.Messages, message.ToParam())
		for _, call := range message.ToolCalls {
			result, err := findOrder(ctx, call.Function.Arguments)
			if err != nil {
				result = "error: " + err.Error() // the model may try again
			}
			params.Messages = append(params.Messages, openai.ToolMessage(result, call.ID))
		}
	}
	return "", errors.New("the model kept calling tools instead of answering")
}

// findOrder is the agent's tool. A real one would look in your database.
func findOrder(ctx context.Context, arguments string) (string, error) {
	return llmtrace.Trace(ctx, "find_order", llmtrace.TypeTool, func(_ context.Context, span *llmtrace.Span) (string, error) {
		var order struct {
			Number int `json:"number"`
		}
		if err := json.Unmarshal([]byte(arguments), &order); err != nil {
			return "", err
		}
		span.SetInput(order)
		time.Sleep(20 * time.Millisecond)
		return fmt.Sprintf("order %d: on its way, arrives on Friday", order.Number), nil
	})
}
