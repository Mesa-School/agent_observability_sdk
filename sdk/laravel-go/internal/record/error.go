package record

import (
	"context"
	"errors"
	"reflect"
)

// An Error is what a span keeps about an error. Status and Code are fixed
// identifiers and always stored. Message is content: a provider's error can
// echo the prompt, and a tool's error its arguments.
type Error struct {
	Type    string
	Status  int
	Code    string
	Message string
}

// DescribeError keeps what identifies err.
func DescribeError(err error) *Error {
	info := &Error{Type: errorType(err), Message: "[message unavailable]"}
	func() {
		defer func() { _ = recover() }() // a broken Error method
		info.Message = err.Error()
	}()
	return info
}

// errorType names the first type in err's chain that says something, skipping
// the ones behind errors.New and fmt.Errorf.
func errorType(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "Canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "DeadlineExceeded"
	}
	for ; err != nil; err = errors.Unwrap(err) {
		t := reflect.TypeOf(err)
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		switch {
		case t.PkgPath() == "errors" || t.PkgPath() == "fmt" || t.Name() == "":
			continue
		case t.Name() == "Error": // too vague alone: url.Error
			return t.String()
		}
		return t.Name()
	}
	return "error"
}
