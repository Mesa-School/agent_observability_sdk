package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// A standIn answers chat calls like a model would, without a network, a key or
// costs. First it asks for the order, then it answers with what it got.
type standIn struct{}

var number = regexp.MustCompile(`\d+`)

func (standIn) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	var chat struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.NewDecoder(req.Body).Decode(&chat); err != nil {
		return nil, err
	}
	time.Sleep(150 * time.Millisecond)

	last := chat.Messages[len(chat.Messages)-1]
	message := map[string]any{"role": "assistant", "content": "I checked. Here is what I found: " + last.Content + "."}
	finish, input, output := "stop", 1480, 24
	if last.Role == "user" {
		order := number.FindString(last.Content)
		if order == "" {
			order = "4821"
		}
		message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": "call_1", "type": "function",
			"function": map[string]any{"name": "find_order", "arguments": fmt.Sprintf(`{"number": %s}`, order)}}}}
		finish, input, output = "tool_calls", 1440, 18
	}
	body, err := json.Marshal(map[string]any{
		"id": "chatcmpl-demo", "object": "chat.completion", "created": time.Now().Unix(), "model": "gpt-6.2-sol",
		"choices": []any{map[string]any{"index": 0, "finish_reason": finish, "message": message}},
		"usage": map[string]any{"prompt_tokens": input, "completion_tokens": output, "total_tokens": input + output,
			"prompt_tokens_details": map[string]any{"cached_tokens": 1024}},
	})
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(string(body))), Request: req}, err
}
