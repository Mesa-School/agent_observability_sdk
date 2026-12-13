package provider

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/cost"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/record"
)

var messagesAPI = API{
	path: "/messages", Label: "chat",
	params: []string{"max_tokens", "temperature", "top_p", "top_k", "thinking", "tool_choice", "stream"},
	content: func(request map[string]json.RawMessage) any {
		given := map[string]json.RawMessage{"messages": request["messages"]}
		if system, ok := request["system"]; ok {
			given["system"] = system
		}
		return given
	},
	NewReply: func(capture bool) Reply { return &messagesReply{capture: capture} },
}

type claudeMessage struct {
	Model      string                     `json:"model"`
	StopReason string                     `json:"stop_reason"`
	Content    json.RawMessage            `json:"content"`
	Usage      map[string]json.RawMessage `json:"usage"`
}

type messagesReply struct {
	claudeMessage
	capture bool
	blocks  map[int]*claudeBlock // of a streamed reply
	err     json.RawMessage
}

// A claudeBlock is a content block that arrives in pieces.
type claudeBlock struct {
	start          map[string]any
	text, thinking strings.Builder
	input          strings.Builder // JSON
}

func (m *messagesReply) Whole(data []byte) {
	_ = json.Unmarshal(data, &m.claudeMessage) // keeps the fields it could read
	if !m.capture {
		m.Content = nil
	}
}

func (m *messagesReply) Event(data []byte) (token, last bool) {
	var event struct {
		Type         string         `json:"type"`
		Index        int            `json:"index"`
		Message      claudeMessage  `json:"message"`
		ContentBlock map[string]any `json:"content_block"`
		Delta        struct {
			StopReason  string `json:"stop_reason"`
			Text        string `json:"text"`
			Thinking    string `json:"thinking"`
			PartialJSON string `json:"partial_json"`
		} `json:"delta"`
		Usage map[string]json.RawMessage `json:"usage"`
		Error json.RawMessage            `json:"error"`
	}
	_ = json.Unmarshal(data, &event)
	switch event.Type {
	case "message_start":
		m.Model, m.Usage = event.Message.Model, event.Message.Usage
	case "content_block_start":
		if m.capture {
			if m.blocks == nil {
				m.blocks = map[int]*claudeBlock{}
			}
			m.blocks[event.Index] = &claudeBlock{start: event.ContentBlock}
		}
	case "content_block_delta":
		if block := m.blocks[event.Index]; block != nil {
			block.text.WriteString(event.Delta.Text)
			block.thinking.WriteString(event.Delta.Thinking)
			block.input.WriteString(event.Delta.PartialJSON)
		}
		return true, false
	case "message_delta":
		if event.Delta.StopReason != "" {
			m.StopReason = event.Delta.StopReason
		}
		// These counts are totals so far, so they replace the earlier ones.
		for name, count := range event.Usage {
			if string(count) != "null" {
				if m.Usage == nil {
					m.Usage = map[string]json.RawMessage{}
				}
				m.Usage[name] = count
			}
		}
	case "message_stop":
		return false, true
	case "error":
		m.err = event.Error
		return false, true
	}
	return false, false
}

func (m *messagesReply) Record(r *record.Record) {
	if m.Model != "" {
		r.Model = m.Model
	}
	if len(m.Usage) > 0 {
		r.Usage, r.UsageKind = m.Usage, cost.UsageAnthropic
	}
	for name, value := range map[string]string{"finish_reason": m.StopReason,
		"service_tier": rawString(m.Usage["service_tier"]), "inference_geo": rawString(m.Usage["inference_geo"])} {
		if value != "" {
			r.Set(name, value)
		}
	}
	if len(m.blocks) > 0 {
		var content []any
		for _, index := range slices.Sorted(maps.Keys(m.blocks)) {
			content = append(content, m.blocks[index].whole())
		}
		r.Output = content
	} else if len(m.Content) > 0 {
		r.Output = m.Content
	}
}

func (b *claudeBlock) whole() any {
	block := b.start
	if block == nil {
		block = map[string]any{}
	}
	if b.text.Len() > 0 {
		block["text"] = b.text.String()
	}
	if b.thinking.Len() > 0 {
		block["thinking"] = b.thinking.String()
	}
	if given := b.input.String(); json.Valid([]byte(given)) {
		block["input"] = json.RawMessage(given)
	} else if given != "" { // cut off midway
		block["input"] = given
	}
	return block
}

func (m *messagesReply) Failure() *record.Error { return streamError(m.err, m) }

func (m *messagesReply) errorCode(e providerError) string { return e.Type }
