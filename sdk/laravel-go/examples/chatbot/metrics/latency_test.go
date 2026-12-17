package metrics

import (
	"math"
	"testing"
	"time"
)

func TestPercentilesAreOffByFivePercentAtMost(t *testing.T) {
	var h Histogram
	for ms := 1; ms <= 1000; ms++ { // 1 ms to 1 s, evenly
		h.Observe(time.Duration(ms) * time.Millisecond)
	}
	counts := h.Counts()
	if counts.Count() != 1000 {
		t.Fatalf("counted %d times, want 1000", counts.Count())
	}
	for p, want := range map[float64]float64{0.5: 500, 0.95: 950, 0.99: 990} {
		got := counts.Percentile(p)
		if got == nil || math.Abs(*got-want)/want > 0.05 {
			t.Errorf("p%v = %v, want %v within 5%%", p*100, got, want)
		}
	}
}

func TestVeryShortAndVeryLongTimesAreKept(t *testing.T) {
	var h Histogram
	h.Observe(0)
	h.Observe(time.Hour) // beyond the last bucket
	counts := h.Counts()
	if counts.Count() != 2 {
		t.Fatalf("counted %d times, want 2", counts.Count())
	}
	if low := *counts.Percentile(0.5); low > smallestMs {
		t.Errorf("the median is %v ms, want the first bucket", low)
	}
	if high := *counts.Percentile(1); high < 20*60*1000 {
		t.Errorf("the longest is %v ms, want the last bucket of about 25 minutes", high)
	}
}

func TestNoTimesHaveNoPercentile(t *testing.T) {
	if p := (Latency{}).Percentile(0.5); p != nil {
		t.Errorf("got %v, want nil", *p)
	}
}

func TestSinceKeepsOnlyTheNewTimes(t *testing.T) {
	var h Histogram
	h.Observe(time.Millisecond)
	before := h.Counts()
	h.Observe(time.Millisecond)
	h.Observe(time.Second)
	newer := h.Counts().Since(before)
	if newer.Count() != 2 {
		t.Errorf("got %d new times, want 2: %v", newer.Count(), newer)
	}
	all := Latency{}
	all.Add(before)
	all.Add(newer)
	if all.Count() != 3 {
		t.Errorf("adding them up gives %d, want 3", all.Count())
	}
}
