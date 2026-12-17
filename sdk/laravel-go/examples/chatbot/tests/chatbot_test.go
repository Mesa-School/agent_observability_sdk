package tests

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/bootstrap"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/services"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

// newChatbot starts the chatbot with a database of its own. Without a key in
// env, the stand-in answers.
func newChatbot(t *testing.T, env map[string]string) (*laraveltest.Client, *mongo.Collection) {
	t.Helper()
	url, spans := spantest.Mongo(t)
	all := map[string]string{"LLMTRACE_MONGO_URL": url, "LLMTRACE_DATABASE": spans.Database().Name(), "OPENROUTER_API_KEY": ""}
	for name, value := range env {
		all[name] = value
	}
	client := laraveltest.New(t, bootstrap.Options(), laraveltest.Env(all))
	t.Cleanup(func() {
		services.From(client.Context()).Traces.Close(client.Context())
		llmtrace.From(client.Context()).Close(client.Context())
	})
	return client, spans
}

type message = map[string]string

func ask(client *laraveltest.Client, user, session string, messages ...message) *webtest.Response {
	return client.PostJSON("/api/chat", map[string]any{"messages": messages, "user_id": user, "session_id": session})
}

func flush(t *testing.T, client *laraveltest.Client) {
	t.Helper()
	if err := llmtrace.From(client.Context()).Flush(client.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestAnAnswerCanBeTracedStepByStep(t *testing.T) {
	client, _ := newChatbot(t, nil)
	answer := ask(client, "asha", "chat-1", message{"role": "user", "content": "what is 18% of 2,450?"}).AssertOK().
		JSON[struct {
		Answer  string `json:"answer"`
		TraceID string `json:"trace_id"`
	}]()
	if !strings.HasSuffix(answer.Answer, "441") {
		t.Errorf("the answer is %q, want it to end in 441", answer.Answer)
	}

	flush(t, client)
	client.GetJSON("/api/traces/"+answer.TraceID).AssertOK().
		AssertJSONPath("trace.question", "what is 18% of 2,450?").
		AssertJSONPath("trace.user_id", "asha").
		AssertJSONPath("trace.llm_calls", 2).
		AssertJSONPath("trace.tool_calls", 1).
		AssertJSONPath("trace.input_tokens", 1440+1480).
		AssertJSONPath("trace.cost_usd", 0.0023688).
		AssertJSONCount("steps", 4).
		AssertJSONPath("steps.0.name", "chat_turn").
		AssertJSONPath("steps.0.depth", 0).
		AssertJSONPath("steps.1.name", "chat gpt-6.2-sol").
		AssertJSONPath("steps.2.name", "calculator").
		AssertJSONPath("steps.2.depth", 1).
		AssertJSONPath("steps.2.input.expression", "18 / 100 * 2450").
		AssertJSONPath("steps.2.output", "441").
		AssertJSONPathWhere("steps.2.milliseconds", func(ms float64) bool { return ms > 0 && ms < 100 }).
		AssertJSONPath("steps.3.cost_source", "computed")
}

func TestTheTracesPageCanShowOneChatOneUserOrEveryone(t *testing.T) {
	client, _ := newChatbot(t, nil)
	for _, who := range [][2]string{{"asha", "chat-1"}, {"asha", "chat-2"}, {"ben", "chat-3"}} {
		ask(client, who[0], who[1], message{"role": "user", "content": "hello from " + who[1]}).AssertOK()
	}
	flush(t, client)
	client.GetJSON("/api/traces").AssertOK().AssertJSONCount("traces", 3).AssertJSONPath("traces.0.question", "hello from chat-3").AssertJSONPath("waiting", 0)
	client.GetJSON("/api/traces?user_id=asha").AssertOK().AssertJSONCount("traces", 2)
	client.GetJSON("/api/traces?session_id=chat-1").AssertOK().AssertJSONCount("traces", 1)
	client.GetJSON("/api/traces?session_id=chat-9").AssertOK().AssertJSONCount("traces", 0)
	client.GetJSON("/api/traces/not-there-yet").AssertOK().AssertJSONPath("trace", nil)
}

func TestTheCostsPageAddsUpThePeriod(t *testing.T) {
	client, spans := newChatbot(t, nil)
	client.GetJSON("/api/costs?hours=24").AssertOK().AssertJSONPath("turns", 0).AssertJSONPath("p50_ms", nil)

	ask(client, "asha", "chat-1", message{"role": "user", "content": "1 + 1"}).AssertOK()
	ask(client, "ben", "chat-2", message{"role": "user", "content": "2 + 2"}).AssertOK()
	flush(t, client)
	// A call that has no price, and one of another application.
	for _, doc := range []bson.M{
		{"project_id": "laravel-chatbot", "type": "llm", "model": "unknown", "parent_span_id": "x", "cost_source": "unpriced"},
		{"project_id": "other", "type": "llm", "model": "other", "cost_usd": spantest.Decimal128(t, "5")},
	} {
		doc["start_time"], doc["end_time"] = client.Now(), client.Now()
		if _, err := spans.InsertOne(t.Context(), doc); err != nil {
			t.Fatal(err)
		}
	}
	client.GetJSON("/api/costs?hours=24").AssertOK().
		AssertJSONPath("turns", 2).
		AssertJSONPath("llm_calls", 5).
		AssertJSONPath("tool_calls", 2).
		AssertJSONPath("errors", 0).
		AssertJSONPath("cost_usd", 0.0047376).
		AssertJSONPath("models.0.key", "gpt-6.2-sol").
		AssertJSONPath("models.1.key", "unknown").
		AssertJSONPath("models.1.cost_usd", 0).
		AssertJSONCount("users", 3).
		AssertJSONPathWhere("p95_ms", func(ms float64) bool { return ms >= 150 }).
		AssertJSONPathWhere("quarters.0.key", func(start time.Time) bool {
			return start.Equal(start.Truncate(15*time.Minute)) && client.Now().Sub(start) < 30*time.Minute
		})
}

func TestRequestsThatMakeNoSenseAreRefused(t *testing.T) {
	client, _ := newChatbot(t, nil)
	ask(client, "asha", "chat-1").AssertStatus(http.StatusUnprocessableEntity)
	ask(client, "asha", "chat-1", message{"role": "user", "content": "  "}).AssertStatus(http.StatusUnprocessableEntity)
	client.GetJSON("/api/costs?hours=0").AssertStatus(http.StatusUnprocessableEntity)
	// What a form on another website can send.
	client.PostBody("/api/chat", "text/plain", []byte(`{"messages": [{"role": "user", "content": "hi"}]}`)).AssertStatus(http.StatusUnsupportedMediaType)
}

func TestTheModelGetsTheWholeChatAndItsOwnReasoningBack(t *testing.T) {
	var requests []string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := new(strings.Builder)
		if err := r.Write(body); err != nil {
			t.Error(err)
		}
		requests = append(requests, body.String())
		w.Header().Set("Content-Type", "application/json")
		if len(requests) == 1 {
			w.Write([]byte(`{"choices": [{"message": {"role": "assistant", "content": null, "reasoning_details": [{"data": "secret-thought"}],
				"tool_calls": [{"id": "c1", "type": "function", "function": {"name": "no_such_tool", "arguments": "{}"}}]}}]}`))
			return
		}
		w.Write([]byte(`{"choices": [{"message": {"role": "assistant", "content": "Done."}}], "usage": {"prompt_tokens": 9, "completion_tokens": 2, "cost": 0.5}}`))
	}))
	defer model.Close()
	client, _ := newChatbot(t, map[string]string{"OPENROUTER_API_KEY": "k", "OPENROUTER_BASE_URL": model.URL, "OPENROUTER_MODEL": "some/model"})
	client.GetJSON("/api/about").AssertJSONPath("live", true).AssertJSONPath("model", "some/model")

	ask(client, "asha", "chat-1", message{"role": "user", "content": "first"}, message{"role": "assistant", "content": "second"},
		message{"role": "user", "content": "third"}).AssertOK().AssertJSONPath("answer", "Done.")
	if len(requests) != 2 {
		t.Fatalf("the model was called %d times, want 2", len(requests))
	}
	for _, want := range []string{`"first"`, `"second"`, `"third"`, `"usage":{"include":true}`} {
		if !strings.Contains(requests[0], want) {
			t.Errorf("the first request has no %s: %s", want, requests[0])
		}
	}
	for _, want := range []string{"secret-thought", `there is no tool called`} {
		if !strings.Contains(requests[1], want) {
			t.Errorf("the second request has no %s: %s", want, requests[1])
		}
	}
	flush(t, client)
	client.GetJSON("/api/traces").AssertJSONPath("traces.0.cost_usd", 0.5).AssertJSONPath("traces.0.errors", 1).AssertJSONPath("traces.0.failed", false)
}

func TestAFailedTurnIsReportedAndTraced(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error": {"code": 401, "message": "No cookie auth credentials found"}}`))
	}))
	defer model.Close()
	client, _ := newChatbot(t, map[string]string{"OPENROUTER_API_KEY": "very-secret", "OPENROUTER_BASE_URL": model.URL})
	response := ask(client, "asha", "chat-1", message{"role": "user", "content": "hi"}).AssertStatus(http.StatusBadGateway)
	if !strings.Contains(response.Body, "No cookie auth credentials found") || strings.Contains(response.Body, "very-secret") {
		t.Errorf("want the reason without the key, got %s", response.Body)
	}
	flush(t, client)
	client.GetJSON("/api/traces").AssertJSONPath("traces.0.failed", true).AssertJSONPath("traces.0.question", "hi")
}

// inRepository makes the chatbot read a .env like the one in the repository.
func inRepository(t *testing.T, env string) *laraveltest.Client {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHATBOT_ENV_DIR", dir)
	return laraveltest.New(t, bootstrap.Options(), laraveltest.Env(map[string]string{"APP_ENV": "testing", "OPENROUTER_API_KEY": ""}))
}

func TestTracesGoToTheMongoDBOfThePythonChatbot(t *testing.T) {
	url, spans := spantest.Mongo(t)
	client := inRepository(t, "MONGO_CONNECTION_STRING="+url+"\nMONGO_DATABASE="+spans.Database().Name()+"\n")
	ask(client, "asha", "chat-1", message{"role": "user", "content": "1 + 1"}).AssertOK()
	flush(t, client)
	// The project keeps the two chatbots apart.
	if n, err := spans.CountDocuments(t.Context(), bson.M{"project_id": "laravel-chatbot"}); n != 4 || err != nil {
		t.Errorf("%d steps are stored, want 4; error: %v", n, err)
	}
	services.From(client.Context()).Traces.Close(client.Context())
	llmtrace.From(client.Context()).Close(client.Context())
}

func TestThePageSaysWhereTracesGoWithoutThePassword(t *testing.T) {
	for _, test := range []struct{ name, env, server, storedIn string }{
		{"Atlas", "MONGO_CONNECTION_STRING=mongodb+srv://me:pa55word@c0.example.mongodb.net/?w=majority\nMONGO_DATABASE=obs", "c0.example.mongodb.net", "obs.llm_spans"},
		{"several servers", "MONGO_CONNECTION_STRING=mongodb://me:pa55word@a:27017,b:27017/", "a:27017,b:27017", "agent_observability.llm_spans"},
		{"LLMTRACE_MONGO_URL wins", "MONGO_CONNECTION_STRING=mongodb://other\nMONGO_DATABASE=other\nLLMTRACE_MONGO_URL=mongodb://mine", "mine", "llmtrace.llm_spans"},
		{"nothing set", "", "127.0.0.1:27017", "llmtrace.llm_spans"},
	} {
		t.Run(test.name, func(t *testing.T) {
			about := inRepository(t, test.env).GetJSON("/api/about").AssertOK().
				AssertJSONPath("server", test.server).AssertJSONPath("stored_in", test.storedIn)
			if strings.Contains(about.Body, "pa55word") {
				t.Error("the page gets the password")
			}
		})
	}
}

func TestAQuestionIsStoredWithTheDeviceItCameFrom(t *testing.T) {
	client, _ := newChatbot(t, nil)
	chrome := client.WithIP("103.21.4.87").WithHeader("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36")
	answer := chrome.PostJSON("/api/chat", map[string]any{"messages": []message{{"role": "user", "content": "1 + 1"}}, "user_id": "asha", "session_id": "chat-1",
		"client": map[string]any{"os": "Windows 11", "timezone": "Asia/Kolkata", "screen": map[string]any{"width": 1920}}}).AssertOK().
		JSON[struct {
		TraceID string `json:"trace_id"`
	}]()
	flush(t, client)
	const from = "desktop, Windows 11, Chrome 143, 103.21.4.0, Asia/Kolkata"
	client.GetJSON("/api/traces/"+answer.TraceID).AssertOK().
		AssertJSONPath("trace.from", from).
		AssertJSONPath("steps.0.metadata.request.route", "/api/chat").
		AssertJSONPath("steps.1.metadata.device.browser", "Chrome"). // the LLM call
		AssertJSONPath("steps.2.metadata.client.screen.width", 1920) // the tool
	client.Command("chatbot:logs").AssertSuccessful().AssertOutputContains("From:   " + from)
}

// Behind a load balancer every request comes from the balancer's address. The
// visitor's own is in X-Forwarded-For, which only a trusted proxy may set.
func TestTheVisitorsAddressIsReadFromTrustedProxiesOnly(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "10.0.0.0/16")
	client, _ := newChatbot(t, nil)
	for _, c := range []struct{ peer, forwarded, stored string }{
		{"10.0.3.7", "103.21.4.87", "103.21.4.0"},        // through the load balancer
		{"198.51.100.20", "103.21.4.87", "198.51.100.0"}, // from anyone else, who can't say where it comes from
	} {
		answer := client.WithIP(c.peer).WithHeader("X-Forwarded-For", c.forwarded).
			PostJSON("/api/chat", map[string]any{"messages": []message{{"role": "user", "content": "1 + 1"}}, "user_id": "asha"}).AssertOK().
			JSON[struct {
			TraceID string `json:"trace_id"`
		}]()
		flush(t, client)
		client.GetJSON("/api/traces/"+answer.TraceID).AssertOK().AssertJSONPath("trace.from", c.stored)
	}
}

func TestTheLogsCommandShowsInputOutputAndTime(t *testing.T) {
	client, _ := newChatbot(t, nil)
	client.Command("chatbot:logs").AssertSuccessful().AssertOutputContains("No questions yet")
	ask(client, "asha", "chat-1", message{"role": "user", "content": "what is 18% of 2,450?"}).AssertOK()
	ask(client, "asha", "chat-1", message{"role": "user", "content": "1 + 1 \x1b[31m"}).AssertOK()
	flush(t, client)
	logs := client.Command("chatbot:logs").AssertSuccessful()
	for _, want := range []string{"asha", "chat-1", "what is 18% of 2,450?", "441", "chat gpt-6.2-sol", "calculator", "18 / 100 * 2450", "µs", " ms", "$0.0023688"} {
		logs.AssertOutputContains(want)
	}
	logs.AssertOutputMissing("\x1b[31m") // a question can't change the terminal's colours
	client.Command("chatbot:logs --last=1").AssertSuccessful().AssertOutputContains("1 + 1").AssertOutputMissing("2,450")
}

func TestThePageSaysHowToStartMongoDBWhenItIsDown(t *testing.T) {
	client := laraveltest.New(t, bootstrap.Options(), laraveltest.Env(map[string]string{"LLMTRACE_MONGO_URL": "mongodb://127.0.0.1:1", "OPENROUTER_API_KEY": ""}))
	for _, path := range []string{"/api/traces", "/api/traces/x", "/api/costs?hours=1", "/api/overview?hours=1", "/api/load?minutes=15", "/api/load/runs"} {
		client.GetJSON(path).AssertStatus(http.StatusServiceUnavailable).AssertSee("systemctl start mongod")
	}
}

func TestThePageAndItsFilesAreServed(t *testing.T) {
	client, _ := newChatbot(t, nil)
	client.Get("/").AssertOK().AssertSee("llmtrace").AssertSee("Load test")
	for _, script := range []string{"/app.js", "/charts.js", "/dashboard.js", "/load.js"} {
		client.Get(script).AssertOK().AssertHeader("Content-Type", "text/javascript; charset=utf-8")
	}
	client.Get("/style.css").AssertOK().AssertHeader("Content-Type", "text/css; charset=utf-8")
	client.Get("/page.go").AssertNotFound()
}

// On a public host the pages show every conversation, and each question costs
// money at the model. CHATBOT_PASSWORD closes them, but not the health check.
func TestAPasswordClosesEveryPageButTheHealthCheck(t *testing.T) {
	t.Setenv("CHATBOT_PASSWORD", "open sesame")
	client, _ := newChatbot(t, nil)
	basic := func(user, password string) string {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
	}
	client.Get("/").AssertStatus(http.StatusUnauthorized).AssertHeader("WWW-Authenticate", `Basic realm="llmtrace", charset="UTF-8"`)
	ask(client, "asha", "chat-1", message{"role": "user", "content": "1 + 1"}).AssertStatus(http.StatusUnauthorized)
	client.WithHeader("Authorization", basic("asha", "sesame")).GetJSON("/api/traces").AssertStatus(http.StatusUnauthorized)
	client.Get("/healthz").AssertOK()

	signedIn := client.WithHeader("Authorization", basic("anyone", "open sesame"))
	signedIn.Get("/").AssertOK().AssertSee("llmtrace")
	signedIn.PostJSON("/api/chat", map[string]any{"messages": []message{{"role": "user", "content": "1 + 1"}}, "user_id": "asha"}).AssertOK()
}

// A load balancer and Kubernetes check the health of a pod at its own IP
// address, which isn't a host the chatbot trusts in production.
func TestTheHealthCheckAnswersOnAnyHost(t *testing.T) {
	client, _ := newChatbot(t, map[string]string{"APP_ENV": "production", "APP_URL": "https://llmtrace.example.org"})
	client.Get("/").AssertStatus(http.StatusBadRequest) // the host isn't trusted
	client.Get("/healthz").AssertOK()
}
