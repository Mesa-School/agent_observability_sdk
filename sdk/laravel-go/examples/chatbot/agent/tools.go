package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/openai/openai-go/v4"

	llmtrace "github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go"
)

// A tool is something the model may ask the agent to do.
type tool struct {
	name, description string
	argument          string // each tool takes one text argument
	run               func(argument string) (string, error)
}

var tools = []tool{
	{"calculator", "Evaluate an arithmetic expression exactly, such as '(1200 * 0.18) / 12'. It knows numbers, + - * / % ** and parentheses.",
		"expression", calculate},
	{"current_time", "The current date and time in an IANA time zone, such as 'Asia/Kolkata' or 'UTC'.", "timezone", currentTime},
	{"search_docs", "Search the notes about llmtrace, agent observability and this chatbot.", "query",
		func(query string) (string, error) { return searchDocs(query), nil }},
}

// toolParams describes the tools to the model.
func toolParams() []openai.ChatCompletionToolUnionParam {
	var params []openai.ChatCompletionToolUnionParam
	for _, t := range tools {
		params = append(params, openai.ChatCompletionFunctionTool(openai.FunctionDefinitionParam{
			Name: t.name, Description: openai.String(t.description),
			Parameters: openai.FunctionParameters{"type": "object", "required": []string{t.argument},
				"properties": map[string]any{t.argument: map[string]any{"type": "string"}}},
		}))
	}
	return params
}

// runTool runs a tool in a span of its own. A failure goes back to the model as
// text, so that it can try again.
func runTool(ctx context.Context, name, arguments string) string {
	result, err := llmtrace.Trace(ctx, name, llmtrace.TypeTool, func(_ context.Context, span *llmtrace.Span) (string, error) {
		var values map[string]any
		if err := json.Unmarshal([]byte(cmp.Or(arguments, "{}")), &values); err != nil {
			return "", fmt.Errorf("the arguments must be a JSON object: %w", err)
		}
		span.SetInput(values)
		i := slices.IndexFunc(tools, func(t tool) bool { return t.name == name })
		if i < 0 {
			return "", fmt.Errorf("there is no tool called %q", name)
		}
		argument, ok := values[tools[i].argument].(string)
		if !ok {
			return "", fmt.Errorf("the argument %q is missing or isn't text", tools[i].argument)
		}
		return tools[i].run(argument)
	})
	if err != nil {
		return "Error: " + err.Error()
	}
	return result
}

func currentTime(timezone string) (string, error) {
	place, err := time.LoadLocation(timezone)
	if err != nil {
		return "", fmt.Errorf("unknown time zone %q: use an IANA name such as Asia/Kolkata", timezone)
	}
	return time.Now().In(place).Format("Monday 2 January 2006, 15:04:05") + " (" + timezone + ")", nil
}

// docs stand in for the documents that a real agent would search.
var docs = []struct{ title, body string }{
	{"Does tracing slow down LLM calls?",
		"No. When a step ends, llmtrace adds it to a queue in memory, which takes a few microseconds. A background goroutine " +
			"writes the queue to MongoDB every second or every 256 steps, so the LLM call never waits for the database."},
	{"What does a trace contain?",
		"One trace per turn of the agent. Each step is a span: the turn itself, every LLM call and every tool call. A span records " +
			"its timing, model, provider, token counts, cost, status and errors, and if you want the prompt and output. Spans share a " +
			"trace_id and point to their parent."},
	{"How is cost calculated?",
		"If the provider reports a cost, as OpenRouter does, that cost is stored as it is (cost_source 'reported'). Otherwise the " +
			"tokens are multiplied by a dated price table (cost_source 'computed'). A model that isn't in the table is marked 'unpriced'."},
	{"Which databases are supported?",
		"The Laravel Go SDK writes to MongoDB only. The Python SDK also supports PostgreSQL, MySQL and JSON Lines files. Writing a " +
			"batch twice never creates duplicates, because each span is stored under its own id."},
	{"What if MongoDB is down?",
		"A failed batch is tried 4 times. After 5 failed batches in a row, the SDK pauses for 30 seconds. Steps that can't be written " +
			"are dropped and counted. The application never waits and never sees an error from tracing."},
	{"Are prompts stored?",
		"Not by default: only timing, tokens, cost and ids are. Set LLMTRACE_CAPTURE_CONTENT=true to store prompts and outputs, and a " +
			"mask function to remove personal data first. This chatbot turns it on, so that the Traces page can show them."},
	{"Where is this chatbot's data?",
		"In MongoDB, in the collection llm_spans of the database llmtrace. Each document is one step. The Traces and Costs pages read " +
			"that collection."},
}

var (
	word     = regexp.MustCompile(`[a-z0-9_]{3,}`)
	stopWord = map[string]bool{"the": true, "and": true, "for": true, "are": true, "does": true, "what": true, "how": true}
)

// searchDocs returns the two notes that share the most words with query. A word
// in a title counts for more.
func searchDocs(query string) string {
	asked := map[string]bool{}
	for _, w := range word.FindAllString(strings.ToLower(query), -1) {
		asked[w] = !stopWord[w]
	}
	shared := func(text string) (n int) {
		seen := map[string]bool{}
		for _, w := range word.FindAllString(strings.ToLower(text), -1) {
			if asked[w] && !seen[w] {
				seen[w] = true
				n++
			}
		}
		return n
	}
	type hit struct {
		score int
		text  string
	}
	var hits []hit
	for _, d := range docs {
		if score := 3*shared(d.title) + shared(d.body); score > 0 {
			hits = append(hits, hit{score, "## " + d.title + "\n" + d.body})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(b.score, a.score) })
	var found []string
	for _, h := range hits[:min(2, len(hits))] {
		found = append(found, h.text)
	}
	return cmp.Or(strings.Join(found, "\n\n"), "No matching notes.")
}
