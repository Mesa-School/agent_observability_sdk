package record

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

type LookupError struct{ id int }

func (e *LookupError) Error() string { return fmt.Sprintf("no account %d", e.id) }

func TestErrorsAreNamedByTheirMostSpecificType(t *testing.T) {
	for want, err := range map[string]error{
		"LookupError":      fmt.Errorf("loading: %w", &LookupError{7}),
		"error":            errors.New("plain"),
		"Canceled":         fmt.Errorf("call: %w", context.Canceled),
		"DeadlineExceeded": context.DeadlineExceeded,
	} {
		if got := DescribeError(err).Type; got != want {
			t.Errorf("DescribeError(%v).Type = %q, want %q", err, got, want)
		}
	}
}
