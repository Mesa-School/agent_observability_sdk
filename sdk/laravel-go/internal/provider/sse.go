package provider

import (
	"bytes"
	"slices"
)

// MaxReplyBytes is the most of one reply, or of one streamed event, that is
// held in memory to be read. Longer ones reach the application as always, but
// are recorded without their usage.
const MaxReplyBytes = 16 << 20

// An SSEParser finds the events in a text/event-stream that arrives in pieces
// of any size.
type SSEParser struct {
	line   []byte // the start of a line whose end hasn't arrived
	data   []byte // the data lines of the current event
	tooBig bool   // skip the rest of the current event
}

// Feed calls event with the data of each event that chunk completes. The data
// is only valid during the call.
func (p *SSEParser) Feed(chunk []byte, event func(data []byte)) {
	for len(chunk) > 0 {
		line, rest, ended := bytes.Cut(chunk, []byte("\n"))
		if !ended {
			p.addToLine(line)
			return
		}
		chunk = rest
		if len(p.line) > 0 {
			p.addToLine(line)
			line = p.line
		}
		p.endLine(bytes.TrimSuffix(line, []byte("\r")), event)
		p.line = p.line[:0]
	}
}

func (p *SSEParser) addToLine(b []byte) {
	if p.tooBig { // all that matters now is whether the line is blank
		b = b[:min(len(b), max(0, 2-len(p.line)))]
	}
	p.line = append(p.line, b...)
	if len(p.line)+len(p.data) > MaxReplyBytes {
		p.tooBig, p.data, p.line = true, nil, slices.Clone(p.line[:2])
	}
}

func (p *SSEParser) endLine(line []byte, event func(data []byte)) {
	if len(line) == 0 { // a blank line ends the event
		if len(p.data) > 0 && !p.tooBig {
			event(p.data[:len(p.data)-1]) // without the last newline
		}
		p.data, p.tooBig = p.data[:0], false
		return
	}
	data, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok || p.tooBig {
		return
	}
	if len(p.data)+len(data) > MaxReplyBytes {
		p.tooBig, p.data = true, nil
		return
	}
	p.data = append(append(p.data, bytes.TrimPrefix(data, []byte(" "))...), '\n')
}
