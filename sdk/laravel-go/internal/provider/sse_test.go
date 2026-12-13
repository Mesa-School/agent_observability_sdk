package provider

import (
	"slices"
	"strings"
	"testing"
)

func events(chunks ...string) (got []string) {
	var p SSEParser
	for _, chunk := range chunks {
		p.Feed([]byte(chunk), func(data []byte) { got = append(got, string(data)) })
	}
	return got
}

func TestEventsAreFoundHoweverTheStreamIsCutUp(t *testing.T) {
	const stream = ": comment\n\nevent: a\ndata: {\"n\":1}\n\ndata:no space\r\n\r\ndata: two\ndata: lines\n\nid: 7\n\ndata: [DONE]\n\n"
	want := []string{`{"n":1}`, "no space", "two\nlines", "[DONE]"}
	if got := events(stream); !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
	if got := events(strings.Split(stream, "")...); !slices.Equal(got, want) {
		t.Errorf("events read one byte at a time = %q, want %q", got, want)
	}
}

func TestAnEventLongerThanAReadBufferIsKept(t *testing.T) {
	long := strings.Repeat("x", 300_000)
	got := events("data: "+long[:100_000], long[100_000:], "\n\ndata: next\n\n")
	if !slices.Equal(got, []string{long, "next"}) {
		t.Errorf("got %d events", len(got))
	}
}

func TestAnEnormousEventIsSkippedInsteadOfFillingMemory(t *testing.T) {
	var p SSEParser
	var got []string
	emit := func(data []byte) { got = append(got, string(data)) }
	chunk := []byte(strings.Repeat("x", 1<<20))
	p.Feed([]byte("data: "), emit)
	for range MaxReplyBytes>>20 + 2 {
		p.Feed(chunk, emit)
	}
	if held := cap(p.line) + cap(p.data); held > 2*MaxReplyBytes {
		t.Errorf("the parser holds %d bytes", held)
	}
	p.Feed([]byte("\n\ndata: next\n\n"), emit)
	if !slices.Equal(got, []string{"next"}) {
		t.Errorf("got %d events", len(got))
	}
}
