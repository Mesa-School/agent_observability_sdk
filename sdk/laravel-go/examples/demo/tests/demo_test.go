package tests

import (
	"strings"
	"testing"

	"go.laravel.com/laraveltest"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/demo/bootstrap"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/spantest"
)

func newDemo(t *testing.T) *laraveltest.Client {
	t.Helper()
	url, spans := spantest.Mongo(t)
	client := laraveltest.New(t, bootstrap.Options(), laraveltest.Env(map[string]string{
		"LLMTRACE_MONGO_URL": url, "LLMTRACE_DATABASE": spans.Database().Name()}))
	t.Cleanup(func() { llmtrace.From(client.Context()).Close(client.Context()) })
	return client
}

// assertTrace checks that text shows the agent with its three steps below it.
func assertTrace(t *testing.T, text string) {
	t.Helper()
	at := 0
	for _, step := range []string{"answer", "├─ chat gpt-6.2-sol", "├─ find_order", "└─ chat gpt-6.2-sol", "Total cost"} {
		i := strings.Index(text[at:], step)
		if i < 0 {
			t.Fatalf("%q is missing or out of order in:\n%s", step, text)
		}
		at += i
	}
}

func TestAskingOnTheCommandLinePrintsTheAnswerAndItsTrace(t *testing.T) {
	result := newDemo(t).Command("demo:ask").AssertSuccessful().AssertOutputContains("on its way")
	assertTrace(t, result.Stdout)
}

func TestAskingInTheBrowserShowsTheAnswerAndItsTrace(t *testing.T) {
	response := newDemo(t).Get("/?q=Where+is+order+4821").AssertOK().AssertSee("on its way")
	assertTrace(t, response.Body)
}

func TestTheDemoSaysHowToStartMongoDBWhenItIsDown(t *testing.T) {
	client := laraveltest.New(t, bootstrap.Options(), laraveltest.Env(map[string]string{"LLMTRACE_MONGO_URL": "mongodb://127.0.0.1:1"}))
	client.Command("demo:ask").AssertFailed().AssertErrorOutputContains("systemctl start mongod")
}

func TestLiveModeNeedsAKey(t *testing.T) {
	client := laraveltest.New(t, bootstrap.Options(), laraveltest.Env(map[string]string{"DEMO_LIVE": "true", "OPENROUTER_API_KEY": ""}))
	client.Command("demo:ask").AssertFailed().AssertErrorOutputContains("OPENROUTER_API_KEY")
}
