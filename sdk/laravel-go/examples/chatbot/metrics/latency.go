// Package metrics measures this process while it serves: how many requests and
// chats it answered, how long the chats took, and how busy the machine was. The
// Load test page shows what it saves every few seconds.
package metrics

import (
	"math"
	"slices"
	"strconv"
	"sync/atomic"
	"time"
)

// Times are counted in buckets that grow by 10% each, from 50 µs up to about 25
// minutes, so a percentile read from them is off by 5% at most. Bucket i holds
// the times above smallest·growth^(i-1) and up to smallest·growth^i.
const (
	smallestMs = 0.05
	growth     = 1.1
	buckets    = 180
)

var logGrowth = math.Log(growth)

func bucketOf(ms float64) int {
	if ms <= smallestMs {
		return 0
	}
	return min(int(math.Ceil(math.Log(ms/smallestMs)/logGrowth)), buckets-1)
}

// middleOf is the time a bucket stands for, in milliseconds.
func middleOf(i int) float64 {
	return smallestMs * math.Pow(growth, float64(i)-0.5)
}

// A Histogram counts times. It is safe to use from many goroutines at once.
type Histogram struct {
	counts [buckets]atomic.Int64
}

// Observe counts one time.
func (h *Histogram) Observe(d time.Duration) {
	h.counts[bucketOf(float64(d)/float64(time.Millisecond))].Add(1)
}

// Counts returns what was counted so far.
func (h *Histogram) Counts() Latency {
	counts := Latency{}
	for i := range h.counts {
		if n := h.counts[i].Load(); n > 0 {
			counts[strconv.Itoa(i)] = n
		}
	}
	return counts
}

// Latency counts times by bucket. Only buckets with a time are kept, keyed by
// their number, so that MongoDB can store it as a document.
type Latency map[string]int64

// Add adds other's counts.
func (l Latency) Add(other Latency) {
	for bucket, n := range other {
		l[bucket] += n
	}
}

// Since returns the counts that weren't in earlier yet.
func (l Latency) Since(earlier Latency) Latency {
	newer := Latency{}
	for bucket, n := range l {
		if n -= earlier[bucket]; n > 0 {
			newer[bucket] = n
		}
	}
	return newer
}

// Count is how many times were counted.
func (l Latency) Count() int64 {
	var total int64
	for _, n := range l {
		total += n
	}
	return total
}

// Percentile returns the time in milliseconds that a share p of the times
// (0.95 for the 95th percentile) are at most, or nil when there are none.
func (l Latency) Percentile(p float64) *float64 {
	type bucket struct {
		index int
		count int64
	}
	var sorted []bucket
	var total int64
	for key, n := range l {
		i, err := strconv.Atoi(key)
		if err != nil || n <= 0 {
			continue
		}
		sorted = append(sorted, bucket{i, n})
		total += n
	}
	if total == 0 {
		return nil
	}
	slices.SortFunc(sorted, func(a, b bucket) int { return a.index - b.index })
	rank := int64(math.Ceil(p * float64(total)))
	var seen int64
	for _, b := range sorted {
		if seen += b.count; seen >= rank {
			ms := middleOf(b.index)
			return &ms
		}
	}
	ms := middleOf(sorted[len(sorted)-1].index)
	return &ms
}
