package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func call(t *testing.T, url string, messages ...map[string]any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"model": "simulated/flash", "messages": messages})
	resp, err := http.Post(url+"/v1/chat/completions", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var reply map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, reply
}

func TestTheSimulatedModelChoosesAToolAndThenAnswers(t *testing.T) {
	model := &Simulated{Think: time.Millisecond, Write: time.Millisecond}
	server := httptest.NewServer(model)
	defer server.Close()

	status, reply := call(t, server.URL, map[string]any{"role": "user", "content": "What is 12 * 12?"})
	if status != http.StatusOK {
		t.Fatalf("status %d: %v", status, reply)
	}
	choice := reply["choices"].([]any)[0].(map[string]any)
	if choice["finish_reason"] != "tool_calls" {
		t.Fatalf("finish_reason is %v, want tool_calls", choice["finish_reason"])
	}
	function := choice["message"].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)["function"].(map[string]any)
	if function["name"] != "calculator" || !strings.Contains(function["arguments"].(string), "12 * 12") {
		t.Errorf("the tool call is %v", function)
	}
	usage := reply["usage"].(map[string]any)
	if usage["cost"].(float64) <= 0 || usage["prompt_tokens"].(float64) < promptTokens {
		t.Errorf("the usage is %v, want tokens and a cost as OpenRouter reports them", usage)
	}
	if reply["model"] != "simulated/flash" {
		t.Errorf("the model is %v", reply["model"])
	}

	_, reply = call(t, server.URL, map[string]any{"role": "user", "content": "What is 12 * 12?"},
		map[string]any{"role": "tool", "content": "144", "tool_call_id": "call_1"})
	answer := reply["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["content"].(string)
	if !strings.HasSuffix(answer, "144") {
		t.Errorf("the answer is %q, want it to end in what the tool said", answer)
	}
	if counts := model.Counts(); counts.Calls != 2 || counts.Waiting != 0 {
		t.Errorf("counts are %+v", counts)
	}
}

func TestTheSimulatedModelTakesAboutTheUsualTime(t *testing.T) {
	model := &Simulated{Think: 80 * time.Millisecond, Write: 80 * time.Millisecond}
	server := httptest.NewServer(model)
	defer server.Close()
	start := time.Now()
	call(t, server.URL, map[string]any{"role": "user", "content": "hello"})
	if took := time.Since(start); took < 70*time.Millisecond || took > 2*time.Second {
		t.Errorf("took %s, want about 80ms", took)
	}
}

func TestTheSimulatedModelFailsAsABusyProviderDoes(t *testing.T) {
	model := &Simulated{Failures: 1}
	server := httptest.NewServer(model)
	defer server.Close()
	status, reply := call(t, server.URL, map[string]any{"role": "user", "content": "hello"})
	if status != http.StatusServiceUnavailable || reply["error"].(map[string]any)["message"] == "" {
		t.Errorf("status %d: %v", status, reply)
	}
	if model.Counts().Failed != 1 {
		t.Errorf("counts are %+v", model.Counts())
	}
	if status, _ := call(t, server.URL); status != http.StatusBadRequest {
		t.Errorf("an empty chat got status %d, want 400", status)
	}
	resp, err := http.Get(server.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /v1/models got status %d, want 404", resp.StatusCode)
	}
}

func TestTheSimulatedModelStopsWaitingWhenTheCallerGivesUp(t *testing.T) {
	model := &Simulated{Think: time.Minute, Write: time.Minute}
	server := httptest.NewServer(model)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	body := strings.NewReader(`{"messages": [{"role": "user", "content": "hello"}]}`)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/chat/completions", body)
	if _, err := http.DefaultClient.Do(req); err == nil {
		t.Fatal("the call succeeded, want it to time out")
	}
	for range 100 {
		if model.Counts().Waiting == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("still waiting: %+v", model.Counts())
}
