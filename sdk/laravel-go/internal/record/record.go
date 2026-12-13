// Package record holds what a span keeps, and turns it into the document that is
// stored.
package record

import (
	"time"

	"github.com/Mesa-School/agent_observability_sdk/sdk/laravel-go/internal/cost"
)

// TypeLLM is the type of a span that is a call to a model.
const TypeLLM = "llm"

// A Record is a finished span, as the request left it. Everything that takes
// time (masking, cutting short, pricing, encoding) happens in [Document], on
// the exporter's goroutine.
type Record struct {
	TraceID, SpanID, ParentID string
	Type, Name                string
	Start, End, FirstToken    time.Time
	Status                    string
	Err                       *Error
	Provider, Model           string
	Usage                     any
	UsageKind                 cost.UsageKind
	Input, Output             any
	Attributes                map[string]any
	Scope                     Scope
}

// Set adds an attribute.
func (r *Record) Set(key string, value any) {
	if r.Attributes == nil {
		r.Attributes = map[string]any{}
	}
	r.Attributes[key] = value
}

// A Scope is what spans started with a context have in common. Laravel carries
// it into queued jobs as JSON, so changing the names of its fields breaks the
// traces of jobs that are waiting while you deploy.
type Scope struct {
	TraceID   string         `json:"trace_id,omitzero"`
	ParentID  string         `json:"parent_id,omitzero"`
	UserID    string         `json:"user_id,omitzero"`
	SessionID string         `json:"session_id,omitzero"`
	Tags      []string       `json:"tags,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	Client    map[string]any `json:"client,omitempty"`
	Request   *Request       `json:"request,omitempty"`
}
