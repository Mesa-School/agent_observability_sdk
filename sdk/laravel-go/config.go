package llmtrace

import "time"

// Config holds llmtrace's settings. Each one starts from the environment
// variable named beside it, and [New] can change any of them in code.
type Config struct {
	// MongoURL is the connection string of the MongoDB server to write to.
	// Tracing is off while it is empty. LLMTRACE_MONGO_URL.
	MongoURL string
	// Database is the database to write to. LLMTRACE_DATABASE, "llmtrace" by default.
	Database string
	// Collection is the collection to write to. LLMTRACE_COLLECTION, "llm_spans" by default.
	Collection string
	// Project separates applications that share a collection. LLMTRACE_PROJECT,
	// "default" by default.
	Project string
	// CaptureContent stores prompts, replies, the results of [Trace] and error
	// messages. It is off by default, because they often contain personal data.
	// LLMTRACE_CAPTURE_CONTENT.
	CaptureContent bool
	// CollectMetadata stores who a span was for and where it ran: the device,
	// network and request, and the server. It is on by default.
	// LLMTRACE_COLLECT_METADATA.
	CollectMetadata bool
	// FullIP stores the user's whole IP address. By default the last part is
	// left out, because an address is personal data. LLMTRACE_FULL_IP.
	FullIP bool
	// Environment is stored with every span, such as "production".
	// LLMTRACE_ENVIRONMENT, or APP_ENV.
	Environment string
	// Release is stored with every span, such as a version or commit.
	// LLMTRACE_RELEASE.
	Release string
	// MaxFieldChars is the length at which an input or output is cut short.
	// LLMTRACE_MAX_FIELD_CHARS, 20,000 by default.
	MaxFieldChars int

	// Mask removes personal data from inputs, outputs and error messages before
	// they are cut short and stored. It receives nil, bool, string, int64,
	// float64, []any or map[string]any, and returns what to store. It runs on a
	// background goroutine. If it panics, the field is stored as redacted.
	Mask func(value any) any
	// Prices prices calls whose provider doesn't report a cost.
	// LLMTRACE_PRICES_FILE names a file for [LoadPrices]. It is a small sample
	// by default.
	Prices *PriceTable

	// BatchSize is the most spans written at once, 256 by default.
	BatchSize int
	// FlushInterval is the longest a span waits in memory, 1 second by default.
	FlushInterval time.Duration
	// MaxQueue is the most spans held in memory, 10,000 by default. While
	// MongoDB can't keep up, further spans are dropped and counted.
	MaxQueue int
	// MaxRetries is how often a failed write is tried again, 3 by default.
	MaxRetries int
}
