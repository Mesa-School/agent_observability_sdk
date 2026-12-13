package record

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"sync"
	"time"
)

var ids struct {
	mu      sync.Mutex
	lastMS  uint64
	counter uint64
}

// NewID returns a UUIDv7 (RFC 9562). Ids made by one process sort in creation
// order even within a millisecond, which is what breaks ties between spans
// whose start times MongoDB rounds to the same millisecond.
func NewID() string {
	var random [10]byte
	rand.Read(random[:]) // never fails: crypto/rand ends the process instead

	ids.mu.Lock()
	if ms := uint64(time.Now().UnixMilli()); ms > ids.lastMS {
		ids.lastMS = ms
		ids.counter = uint64(binary.BigEndian.Uint16(random[8:])) & 0x7FF // random start, room to count up
	} else if ids.counter++; ids.counter > 0xFFF { // counter used up: borrow the next millisecond
		ids.lastMS++
		ids.counter = 0
	}
	high := ids.lastMS<<16 | 0x7000 | ids.counter
	ids.mu.Unlock()

	var b [16]byte
	binary.BigEndian.PutUint64(b[:8], high)
	copy(b[8:], random[:8])
	b[8] = b[8]&0x3F | 0x80

	var s [36]byte
	hex.Encode(s[0:8], b[0:4])
	hex.Encode(s[9:13], b[4:6])
	hex.Encode(s[14:18], b[6:8])
	hex.Encode(s[19:23], b[8:10])
	hex.Encode(s[24:36], b[10:16])
	s[8], s[13], s[18], s[23] = '-', '-', '-', '-'
	return string(s[:])
}
