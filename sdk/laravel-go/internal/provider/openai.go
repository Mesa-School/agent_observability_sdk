package provider

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/cost"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/record"
)

var openAIParams = []string{"temperature", "top_p", "max_tokens", "max_completion_tokens", "max_output_tokens", "n", "seed",
	"presence_penalty", "frequency_penalty", "reasoning_effort", "reasoning", "parallel_tool_calls", "tool_choice", "stream"}

var chatAPI = API{
	path: "/chat/completions", Label: "chat", params: openAIParams,
	content:  func(request map[string]json.RawMessage) any { return request["messages"] },
	NewReply: func(capture bool) Reply { return &chatReply{capture: capture} },
}

var responsesAPI = API{
	path: "/responses", Label: "responses", params: openAIParams,
	content: func(request map[string]json.RawMessage) any {
		given := map[string]json.RawMessage{}
		for _, name := range []string{"instructions", "input"} {
			if v, ok := request[name]; ok {
				given[name] = v
			}
		}
		return given
	},
	NewReply: func(capture bool) Reply { return &responsesReply{capture: capture} },
}

// openAICommon is what both of OpenAI's APIs send.
type openAICommon struct {
	Model       string          `json:"model"`
	ServiceTier string          `json:"service_tier"`
	Provider    string          `json:"provider"` // OpenRouter: who served the call
	Usage       json.RawMessage `json:"usage"`
	Error       json.RawMessage `json:"error"`
}

// merge takes over the fields that are set in a later piece of the reply.
func (c *openAICommon) merge(next openAICommon) {
	for _, f := range []struct {
		have *string
		next string
	}{{&c.Model, next.Model}, {&c.ServiceTier, next.ServiceTier}, {&c.Provider, next.Provider}} {
		if f.next != "" {
			*f.have = f.next
		}
	}
	for _, f := range []struct {
		have *json.RawMessage
		next json.RawMessage
	}{{&c.Usage, next.Usage}, {&c.Error, next.Error}} {
		if len(f.next) > 0 && string(f.next) != "null" {
			*f.have = f.next
		}
	}
}

func (c *openAICommon) record(r *record.Record, kind cost.UsageKind, finish string) {
	if c.Model != "" {
		r.Model = c.Model
	}
	if len(c.Usage) > 0 {
		r.Usage, r.UsageKind = c.Usage, kind
	}
	for name, value := range map[string]string{"service_tier": c.ServiceTier, "upstream_provider": c.Provider, "finish_reason": finish} {
		if value != "" {
			r.Set(name, value)
		}
	}
}

func (c *openAICommon) errorCode(e providerError) string {
	code, _ := e.Code.(string)
	return code
}

type chatReply struct {
	openAICommon
	capture   bool
	finish    string
	messages  []json.RawMessage // of a whole reply
	text      strings.Builder   // of a streamed one
	toolCalls map[int]*toolCall
	streamed  bool
}

type toolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type chatPiece struct {
	openAICommon
	Choices []struct {
		Index        int             `json:"index"`
		FinishReason string          `json:"finish_reason"`
		Message      json.RawMessage `json:"message"`
		Delta        struct {
			Content   any `json:"content"` // text, but some servers send lists
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
}

func (c *chatReply) Whole(data []byte) {
	var reply chatPiece
	_ = json.Unmarshal(data, &reply) // keeps the fields it could read
	c.merge(reply.openAICommon)
	for i, choice := range reply.Choices {
		if i == 0 {
			c.finish = choice.FinishReason
		}
		if c.capture {
			c.messages = append(c.messages, choice.Message)
		}
	}
}

func (c *chatReply) Event(data []byte) (token, last bool) {
	if strings.HasPrefix(string(data[:min(len(data), 6)]), "[DONE]") {
		return false, true
	}
	c.streamed = true
	var chunk chatPiece
	_ = json.Unmarshal(data, &chunk)
	c.merge(chunk.openAICommon)
	for _, choice := range chunk.Choices {
		if choice.Index != 0 {
			continue
		}
		if choice.FinishReason != "" {
			c.finish = choice.FinishReason
		}
		if text, _ := choice.Delta.Content.(string); text != "" {
			token = true
			if c.capture {
				c.text.WriteString(text)
			}
		}
		for _, piece := range choice.Delta.ToolCalls {
			token = true
			if !c.capture {
				continue
			}
			if c.toolCalls == nil {
				c.toolCalls = map[int]*toolCall{}
			}
			call := c.toolCalls[piece.Index]
			if call == nil {
				call = &toolCall{}
				c.toolCalls[piece.Index] = call
			}
			if piece.ID != "" {
				call.ID = piece.ID
			}
			if piece.Function.Name != "" {
				call.Name = piece.Function.Name
			}
			call.Arguments += piece.Function.Arguments
		}
	}
	return token, c.Error != nil
}

func (c *chatReply) Record(r *record.Record) {
	c.openAICommon.record(r, cost.UsageOpenAIChat, c.finish)
	switch {
	case !c.capture:
	case c.streamed:
		message := map[string]any{"role": "assistant", "content": c.text.String()}
		if len(c.toolCalls) > 0 {
			var calls []*toolCall
			for _, index := range slices.Sorted(maps.Keys(c.toolCalls)) {
				calls = append(calls, c.toolCalls[index])
			}
			message["tool_calls"] = calls
		}
		r.Output = message
	case len(c.messages) == 1:
		r.Output = c.messages[0]
	case len(c.messages) > 1:
		r.Output = c.messages
	}
}

func (c *chatReply) Failure() *record.Error { return streamError(c.Error, c) }

type responsesReply struct {
	openAICommon
	capture bool
	Status  string
	Output  json.RawMessage
	text    strings.Builder // until the final event brings the whole output
}

type responseObject struct {
	openAICommon
	Status string          `json:"status"`
	Output json.RawMessage `json:"output"`
}

func (p *responsesReply) take(o responseObject) {
	p.merge(o.openAICommon)
	p.Status = o.Status
	if p.capture {
		p.Output = o.Output
	}
}

func (p *responsesReply) Whole(data []byte) {
	var reply responseObject
	_ = json.Unmarshal(data, &reply)
	p.take(reply)
}

func (p *responsesReply) Event(data []byte) (token, last bool) {
	var event struct {
		Type     string         `json:"type"`
		Delta    any            `json:"delta"`
		Response responseObject `json:"response"`
	}
	_ = json.Unmarshal(data, &event)
	switch event.Type {
	case "response.output_text.delta":
		if text, _ := event.Delta.(string); p.capture {
			p.text.WriteString(text)
		}
		return true, false
	case "response.function_call_arguments.delta":
		return true, false
	case "response.completed", "response.incomplete", "response.failed":
		p.take(event.Response)
		return false, true
	case "error": // the event itself is the error object
		p.Error = slices.Clone(data)
		return false, true
	}
	return false, false
}

func (p *responsesReply) Record(r *record.Record) {
	p.openAICommon.record(r, cost.UsageOpenAIResponses, p.Status)
	if len(p.Output) > 0 {
		r.Output = p.Output
	} else if p.text.Len() > 0 {
		r.Output = map[string]any{"text": p.text.String()}
	}
}

func (p *responsesReply) Failure() *record.Error {
	if info := streamError(p.Error, p); info != nil {
		return info
	}
	if p.Status == "failed" {
		return &record.Error{Type: "APIError", Message: fmt.Sprintf("response %s", p.Status)}
	}
	return nil
}
