// Package agent holds the chatbot's agent. Each of its turns is one trace:
//
//	chat_turn            the agent
//	├─ chat <model>      the model decides to use a tool
//	├─ calculator        the tool
//	└─ chat <model>      the model writes the answer
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/param"
	"go.laravel.com/config"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
)

const (
	// maxSteps keeps a confused model from calling tools forever.
	maxSteps = 6

	standInModel = "gpt-6.2-sol"

	systemPrompt = "You are a helpful assistant in a demo of agent observability. Use your tools when they help: calculator for any " +
		"arithmetic, current_time for dates and times, search_docs for questions about llmtrace, tracing, costs or this chatbot. " +
		"Answer briefly."
)

// An Agent answers in a chat, with the help of its tools.
type Agent struct {
	llm openai.Client
	// Model is the model that answers.
	Model string
	// Live is false when a stand-in answers instead of a real model.
	Live bool
}

// New returns an agent that uses OpenRouter, or a stand-in when
// OPENROUTER_API_KEY isn't set.
func New(env *config.Env) *Agent {
	// The middleware records every call to the model.
	options := []option.RequestOption{option.WithMiddleware(llmtrace.Middleware)}
	key := env.String("OPENROUTER_API_KEY", "")
	if key == "" {
		options = append(options, option.WithBaseURL("https://stand-in.invalid/v1"), option.WithAPIKey("none"),
			option.WithHTTPClient(&http.Client{Transport: standIn{}}))
		return &Agent{llm: openai.NewClient(options...), Model: standInModel}
	}
	// Many questions at once each need a connection to the model. Go keeps two
	// idle connections to a server, and would open a new one for most calls.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 4096
	options = append(options, option.WithAPIKey(key), option.WithHTTPClient(&http.Client{Transport: transport}),
		option.WithBaseURL(env.String("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1")),
		option.WithUnsafeAllowHTTP(),              // for a model on this machine; others still need HTTPS
		option.WithJSONSet("usage.include", true)) // has OpenRouter report what each call cost
	return &Agent{llm: openai.NewClient(options...), Model: env.String("OPENROUTER_MODEL", "google/gemini-3.7-flash"), Live: true}
}

// A Message is one line of the chat. Its role is "user" or "assistant".
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Reply answers the last message of a chat. It also returns the id of the trace,
// even when the agent failed.
func (a *Agent) Reply(ctx context.Context, chat []Message, who llmtrace.Details) (answer, traceID string, err error) {
	if len(chat) == 0 {
		return "", "", errors.New("the chat is empty")
	}
	ctx = llmtrace.With(ctx, who) // every step says whom it was for
	answer, err = llmtrace.Trace(ctx, "chat_turn", llmtrace.TypeAgent, func(ctx context.Context, span *llmtrace.Span) (string, error) {
		traceID = span.TraceID()
		span.SetInput(chat[len(chat)-1].Content)
		return a.answer(ctx, chat)
	})
	return answer, traceID, err
}

// answer lets the model use tools until it has an answer.
func (a *Agent) answer(ctx context.Context, chat []Message) (string, error) {
	params := openai.ChatCompletionNewParams{
		Model:    a.Model,
		Messages: []openai.ChatCompletionMessageParamUnion{openai.SystemMessage(systemPrompt)},
		Tools:    toolParams(),
	}
	for _, m := range chat {
		if m.Role == "assistant" {
			params.Messages = append(params.Messages, openai.AssistantMessage(m.Content))
		} else {
			params.Messages = append(params.Messages, openai.UserMessage(m.Content))
		}
	}
	for step := range maxSteps + 1 {
		if step == maxSteps { // no more tools: answer with what you have
			params.ToolChoice = openai.ChatCompletionToolChoiceOptionUnionParam{OfAuto: openai.String("none")}
		}
		reply, err := a.llm.Chat.Completions.New(ctx, params)
		if err != nil {
			return "", err
		}
		if len(reply.Choices) == 0 {
			return "", errors.New("the model sent an empty reply")
		}
		message := reply.Choices[0].Message
		if len(message.ToolCalls) == 0 || step == maxSteps {
			return message.Content, nil
		}
		// Sent back whole: Gemini needs its reasoning_details along with the tool
		// results, and message.ToParam() would leave them out.
		whole := param.Override[openai.ChatCompletionAssistantMessageParam](json.RawMessage(message.RawJSON()))
		params.Messages = append(params.Messages, openai.ChatCompletionMessageParamUnion{OfAssistant: &whole})
		for _, call := range message.ToolCalls {
			result := runTool(ctx, call.Function.Name, call.Function.Arguments)
			params.Messages = append(params.Messages, openai.ToolMessage(result, call.ID))
		}
	}
	return "", nil // not reached: the last step always returns
}
