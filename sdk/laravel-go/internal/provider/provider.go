// Package provider reads the requests and replies of the LLM APIs that are
// recorded. To support another API, add an [API] to the list in this file and a
// [Reply] that understands its answers.
package provider

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/record"
)

// An API is one kind of endpoint that is recorded.
type API struct {
	Label    string // what its spans are called
	NewReply func(capture bool) Reply

	path    string   // what the URL's path ends in
	params  []string // stored from the request: settings, not content
	content func(request map[string]json.RawMessage) any
}

// A Reply reads what a provider answered.
type Reply interface {
	// Whole reads a complete reply.
	Whole(data []byte)
	// Event reads one event of a streamed reply. It reports whether the event
	// carries generated text or tool calls, and whether it is the last.
	Event(data []byte) (token, last bool)
	// Record stores what was read.
	Record(r *record.Record)
	// Failure describes an error reported inside the reply, or is nil.
	Failure() *record.Error
	// errorCode picks the short code out of an HTTP error's body.
	errorCode(e providerError) string
}

var apis = []*API{&chatAPI, &responsesAPI, &messagesAPI}

// APIOf returns the kind of endpoint req calls, or nil when it isn't recorded.
func APIOf(req *http.Request) *API {
	if req.Method != http.MethodPost || req.URL == nil {
		return nil
	}
	for _, api := range apis {
		if strings.HasSuffix(req.URL.Path, api.path) {
			return api
		}
	}
	return nil
}

// Describe stores what req asks for, and with capture also its content. It may
// call update more than once, so what it found before a problem is kept.
func (api *API) Describe(req *http.Request, capture bool, update func(change func(r *record.Record))) {
	provider := "anthropic"
	if api != &messagesAPI {
		provider = providerName(req.URL.Hostname())
	}
	update(func(r *record.Record) {
		r.Provider = provider
		if retry, err := strconv.Atoi(req.Header.Get("X-Stainless-Retry-Count")); err == nil && retry > 0 {
			r.Set("retry_count", retry)
		}
	})

	// GetBody returns a copy, so the request still has its body to send.
	if req.GetBody == nil {
		return
	}
	body, err := req.GetBody()
	if err != nil {
		return
	}
	defer body.Close()
	var request map[string]json.RawMessage
	if json.NewDecoder(body).Decode(&request) != nil {
		return
	}
	params := map[string]json.RawMessage{}
	for _, name := range api.params {
		if v := request[name]; len(v) > 0 && v[0] != '[' && v[0] != 'n' { // no lists or null
			params[name] = v
		}
	}
	model := rawString(request["model"])
	tools := toolNames(request["tools"])
	update(func(r *record.Record) {
		r.Model = model
		r.Name = strings.TrimSpace(r.Name + " " + model)
		r.Set("request_model", model)
		if len(params) > 0 {
			r.Set("params", params)
		}
		if tier := rawString(request["service_tier"]); tier != "" {
			r.Set("service_tier", tier)
		}
		if len(tools) > 0 {
			r.Set("tools", tools)
		}
		if capture {
			r.Input = api.content(request)
		}
	})
}

func rawString(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

func toolNames(raw json.RawMessage) []string {
	var tools []struct {
		Name, Type string
		Function   struct{ Name string }
	}
	_ = json.Unmarshal(raw, &tools)
	var names []string
	for _, tool := range tools {
		for _, name := range []string{tool.Name, tool.Function.Name, tool.Type} {
			if name != "" {
				names = append(names, name)
				break
			}
		}
	}
	return names
}

// providerName names who is behind an OpenAI-compatible API.
func providerName(host string) string {
	host = strings.ToLower(host)
	switch {
	case host == "api.openai.com":
		return "openai"
	case host == "openrouter.ai" || strings.HasSuffix(host, ".openrouter.ai"):
		return "openrouter"
	case strings.HasSuffix(host, ".openai.azure.com"):
		return "azure_openai"
	}
	return host
}

// A providerError is the error object all supported providers send.
type providerError struct {
	Code    any    `json:"code"`
	Type    string `json:"type"`
	Message string `json:"message"`
}

// statusErrors names HTTP errors like the Python SDKs do, so the errors that
// llmtrace stores from both languages can be counted together.
var statusErrors = map[int]string{
	400: "BadRequestError", 401: "AuthenticationError", 403: "PermissionDeniedError", 404: "NotFoundError",
	409: "ConflictError", 422: "UnprocessableEntityError", 429: "RateLimitError",
}

// HTTPError describes an answer with an error status.
func HTTPError(status int, body []byte, reply Reply) *record.Error {
	info := &record.Error{Type: statusErrors[status], Status: status}
	if status >= 500 {
		info.Type = "InternalServerError"
	} else if info.Type == "" {
		info.Type = "APIStatusError"
	}
	var answer struct{ Error providerError }
	if json.Unmarshal(body, &answer) == nil {
		info.Code, info.Message = safeCode(reply.errorCode(answer.Error)), answer.Error.Message
	}
	return info
}

// streamError describes an error object inside a reply that began well.
func streamError(raw json.RawMessage, reply Reply) *record.Error {
	var e providerError
	if len(raw) == 0 || string(raw) == "null" || json.Unmarshal(raw, &e) != nil {
		return nil
	}
	return &record.Error{Type: "APIError", Code: safeCode(reply.errorCode(e)), Message: e.Message}
}

var codeFormat = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,64}$`)

// safeCode drops anything that isn't a short identifier, because codes are
// stored even when content isn't.
func safeCode(code string) string {
	if codeFormat.MatchString(code) {
		return code
	}
	return ""
}
