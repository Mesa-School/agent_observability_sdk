// Package hook gives the SDK's own tests, which live in the tests folder, what
// applications can't reach.
package hook

// NewWithStore is llmtrace.New with a store that takes the place of MongoDB.
// Package llmtrace sets it. Its type is
//
//	func(store export.Store, configure ...func(*llmtrace.Config)) *llmtrace.Tracer
//
// which this package can't name, because llmtrace imports it.
var NewWithStore any
