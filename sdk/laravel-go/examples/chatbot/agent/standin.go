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

// A standIn answers in place of a model while there is no API key, so that the
// chatbot and its tests run without a network or costs. It only picks a tool,
// and then repeats what the tool said.
type standIn struct{}

var (
	percentOf  = regexp.MustCompile(`([\d.,]+)\s*% of ([\d.,]*\d)`)
	arithmetic = regexp.MustCompile(`[\d(][\d\s.,()]*[-+*/%][-+*/%\d\s.,()]*[\d)]`)
	aboutTime  = regexp.MustCompile(`(?i)\b(time|date|day|today)\b`)
)

func pickTool(question string) (name, arguments string) {
	argument, value := "query", question
	if m := percentOf.FindStringSubmatch(question); m != nil {
		name, argument, value = "calculator", "expression", m[1]+" / 100 * "+m[2]
	} else if sum := arithmetic.FindString(question); sum != "" {
		name, argument, value = "calculator", "expression", sum
	} else if aboutTime.MatchString(question) {
		name, argument, value = "current_time", "timezone", "UTC"
	} else {
		name = "search_docs"
	}
	if name == "calculator" {
		value = strings.ReplaceAll(value, ",", "")
	}
	data, _ := json.Marshal(map[string]string{argument: value})
	return name, string(data)
}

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
	message := map[string]any{"role": "assistant", "content": "This is a stand-in, not a real model. Here is what its tool found:\n\n" + last.Content}
	finish, input, output := "stop", 1480, 24
	if last.Role == "user" {
		name, arguments := pickTool(last.Content)
		message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": "call_1", "type": "function",
			"function": map[string]any{"name": name, "arguments": arguments}}}}
		finish, input, output = "tool_calls", 1440, 18
	}
	body, err := json.Marshal(map[string]any{
		"id": "chatcmpl-demo", "object": "chat.completion", "created": time.Now().Unix(), "model": standInModel,
		"choices": []any{map[string]any{"index": 0, "finish_reason": finish, "message": message}},
		"usage": map[string]any{"prompt_tokens": input, "completion_tokens": output, "total_tokens": input + output,
			"prompt_tokens_details": map[string]any{"cached_tokens": 1024}},
	})
	if err != nil {
		return nil, fmt.Errorf("stand-in: %w", err)
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(string(body))), Request: req}, nil
}
