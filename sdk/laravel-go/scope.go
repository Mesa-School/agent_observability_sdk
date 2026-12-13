package llmtrace

import (
	"context"
	"maps"
	"slices"

	"go.laravel.com/log"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/jsonvalue"
	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/record"
)

// scopeKey names the hidden context value that holds the [record.Scope].
const scopeKey = "llmtrace"

func scopeOf(ctx context.Context) record.Scope {
	s, _ := log.Hidden[record.Scope](ctx, scopeKey)
	return s
}

func withScope(ctx context.Context, s record.Scope) context.Context {
	return log.WithHidden(ctx, scopeKey, s)
}

// Details say whom and what a piece of work was for.
type Details struct {
	UserID    string
	SessionID string
	Tags      []string
	// Metadata is stored in the attributes of each span. Like the other
	// details, it is stored even when content capture is off, and isn't masked.
	Metadata map[string]any
}

// With returns a context whose spans carry the details, also in jobs queued
// with it. It adds to the details ctx already has: tags and metadata are
// merged, and empty fields change nothing.
//
//	ctx := llmtrace.With(r, llmtrace.Details{UserID: user.ID, SessionID: chat.ID})
func With(ctx context.Context, d Details) context.Context {
	s := scopeOf(ctx)
	if d.UserID != "" {
		s.UserID = d.UserID
	}
	if d.SessionID != "" {
		s.SessionID = d.SessionID
	}
	// Copied rather than changed: the outer context still uses them.
	s.Tags = slices.Clone(s.Tags)
	for _, tag := range d.Tags {
		if !slices.Contains(s.Tags, tag) {
			s.Tags = append(s.Tags, tag)
		}
	}
	if len(d.Metadata) > 0 {
		merged := maps.Clone(s.Metadata)
		if merged == nil {
			merged = map[string]any{}
		}
		for k, v := range d.Metadata {
			merged[k] = jsonvalue.Snapshot(v)
		}
		s.Metadata = merged
	}
	return withScope(ctx, s)
}
