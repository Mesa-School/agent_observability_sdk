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
	// Client is what the user's browser or app tells about itself, such as its
	// version, the time zone and the screen. It is stored in metadata.client,
	// beside what llmtrace finds out on its own. More than 4,000 characters are
	// cut short.
	Client map[string]any
}

// With returns a context whose spans carry the details, also in jobs queued
// with it. It adds to the details ctx already has: tags, metadata and client
// are merged, and empty fields change nothing.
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
	s.Metadata = merged(s.Metadata, d.Metadata)
	s.Client = merged(s.Client, d.Client)
	return withScope(ctx, s)
}

// merged returns a copy of old with a snapshot of each value in changes.
func merged(old, changes map[string]any) map[string]any {
	if len(changes) == 0 {
		return old
	}
	result := maps.Clone(old)
	if result == nil {
		result = map[string]any{}
	}
	for k, v := range changes {
		result[k] = jsonvalue.Snapshot(v)
	}
	return result
}
