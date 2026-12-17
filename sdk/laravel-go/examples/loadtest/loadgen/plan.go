package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// A plan is how many questions a second to send over time. Each stage moves
// the rate in a straight line, from where the stage before left it (or from 0)
// to its own rate, over its duration.
type plan []stage

type stage struct {
	last time.Duration
	rate float64 // a second, at the end of the stage
}

// parsePlan reads stages such as "1m:50,5m:500,2m:500": rise to 50 a second
// over a minute, then to 500 over five minutes, and stay at 500 for two.
func parsePlan(text string) (plan, error) {
	var p plan
	for part := range strings.SplitSeq(text, ",") {
		last, rate, ok := strings.Cut(strings.TrimSpace(part), ":")
		d, err := time.ParseDuration(last)
		if !ok || err != nil || d <= 0 {
			return nil, fmt.Errorf("%q is not a stage: write a time and a rate a second, such as 2m:100", part)
		}
		r, err := strconv.ParseFloat(rate, 64)
		if err != nil || r < 0 {
			return nil, fmt.Errorf("%q is not a stage: the rate after the colon must be a number of questions a second", part)
		}
		p = append(p, stage{d, r})
	}
	if len(p) == 0 {
		return nil, fmt.Errorf("the plan is empty")
	}
	return p, nil
}

// steady returns a plan that rises to rate quickly and stays there.
func steady(rate float64, last time.Duration) plan {
	rise := min(30*time.Second, last/10)
	return plan{{rise, rate}, {last - rise, rate}}
}

func (p plan) String() string {
	parts := make([]string, len(p))
	for i, s := range p {
		parts[i] = short(s.last) + ":" + strconv.FormatFloat(s.rate, 'f', -1, 64)
	}
	return strings.Join(parts, ",")
}

// short writes 2m rather than 2m0s.
func short(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d%time.Second == 0:
		return fmt.Sprintf("%ds", d/time.Second)
	}
	return d.String()
}

// Duration is how long the plan lasts.
func (p plan) Duration() time.Duration {
	var total time.Duration
	for _, s := range p {
		total += s.last
	}
	return total
}

// Peak is the highest rate.
func (p plan) Peak() float64 {
	var peak float64
	for _, s := range p {
		peak = max(peak, s.rate)
	}
	return peak
}

// RateAt is the rate a second at a time into the plan.
func (p plan) RateAt(at time.Duration) float64 {
	from := 0.0
	for _, s := range p {
		if at <= s.last {
			return from + (s.rate-from)*at.Seconds()/s.last.Seconds()
		}
		at -= s.last
		from = s.rate
	}
	return 0
}

// SentBy is how many questions the plan has sent by a time into it.
func (p plan) SentBy(at time.Duration) float64 {
	from, total := 0.0, 0.0
	for _, s := range p {
		e := min(at, s.last).Seconds()
		total += from*e + (s.rate-from)*e*e/(2*s.last.Seconds())
		if at <= s.last {
			return total
		}
		at -= s.last
		from = s.rate
	}
	return total
}
