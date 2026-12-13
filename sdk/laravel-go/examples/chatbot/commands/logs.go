// Package commands holds the chatbot's console commands.
package commands

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.laravel.com/console"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/services"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/examples/chatbot/traces"
)

// Logs prints the latest questions: what went in, what came out, and how long
// each step took. Run it with make logs.
type Logs struct {
	last int
}

// Name implements laravel.Command.
func (*Logs) Name() string { return "chatbot:logs" }

// Description implements laravel.Command.
func (*Logs) Description() string { return "Show the latest questions with their steps, from MongoDB" }

// Flags declares --last.
func (l *Logs) Flags(flags *flag.FlagSet) {
	flags.IntVar(&l.last, "last", 5, "Show this `many` questions")
}

// Run implements laravel.Command.
func (l *Logs) Run(ctx context.Context, c *console.Console) error {
	reader := services.From(ctx).Traces
	defer reader.Close(context.WithoutCancel(ctx))
	found, err := reader.Recent(ctx, "", "")
	if err != nil {
		return err
	}
	c.Linef("%s.%s on %s, project %s", reader.Database, reader.Collection, reader.Server(), reader.Project)
	if len(found) == 0 {
		c.Line("No questions yet. Run make chat and ask the agent something.")
		return nil
	}
	found = found[:min(max(l.last, 1), len(found))]
	for _, t := range slices.Backward(found) { // the newest comes last, next to the prompt
		_, steps, err := reader.Get(ctx, t.ID)
		if err != nil {
			return err
		}
		c.NewLine()
		c.Linef("%s  user %s  chat %s", t.Time.UTC().Format("2006-01-02 15:04:05 UTC"), oneLine(t.UserID, 40), oneLine(t.SessionID, 40))
		if t.From != "" {
			c.Linef("From:   %s", oneLine(t.From, 300))
		}
		c.Linef("Input:  %s", oneLine(t.Question, 300))
		c.Linef("Output: %s", oneLine(t.Answer, 300))
		rows := make([][]string, len(steps))
		for i, s := range steps {
			rows[i] = row(&s)
		}
		if len(rows) > 0 { // the first step is the whole question, so it gets the totals
			rows[0][3], rows[0][4] = used(t.InputTokens, t.OutputTokens, t.Cost)
		}
		c.Table([]string{"Step", "Type", "Time", "Tokens", "Cost", "Details"}, rows)
	}
	return nil
}

func row(s *traces.Step) []string {
	name, tokens, cost, details := s.Name, "", "", ""
	if s.Depth > 0 {
		name = strings.Repeat("  ", s.Depth-1) + "└ " + name
	}
	switch s.Type {
	case "llm":
		tokens, cost = used(s.InputTokens, s.OutputTokens, s.Cost)
	case "tool":
		details = oneLine(s.Input, 60) + " gave " + oneLine(s.Output, 60)
	}
	if s.Status == "error" {
		details = "failed: " + oneLine(s.Error, 120)
	}
	return []string{oneLine(name, 60), s.Type, took(s.Milliseconds), tokens, cost, details}
}

func used(input, output int64, cost traces.Dollars) (tokens, dollars string) {
	dollars = "unknown"
	if cost != "" {
		dollars = "$" + string(cost)
	}
	return fmt.Sprintf("%d in, %d out", input, output), dollars
}

// took writes a time in the unit that suits it.
func took(ms float64) string {
	switch d := time.Duration(ms * float64(time.Millisecond)); {
	case d < time.Millisecond:
		return fmt.Sprintf("%d µs", d.Round(time.Microsecond).Microseconds())
	case d < time.Second:
		return fmt.Sprintf("%.1f ms", ms)
	default:
		return fmt.Sprintf("%.2f s", ms/1000)
	}
}

// oneLine returns value as at most limit characters of plain text. Users and
// models wrote it, so it may hold codes that would control the terminal.
func oneLine(value any, limit int) string {
	text, ok := value.(string)
	if !ok {
		data, err := json.Marshal(value)
		if err != nil || value == nil {
			return "(nothing recorded)"
		}
		text = string(data)
	}
	clean := []rune(strings.TrimRightFunc(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text), unicode.IsSpace))
	if len(clean) > limit {
		return string(clean[:limit]) + "…"
	}
	return string(clean)
}
