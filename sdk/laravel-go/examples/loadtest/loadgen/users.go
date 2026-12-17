package main

import (
	"fmt"
	"math/rand/v2"
)

// A device is someone's phone or computer, as the chatbot's page and the
// browser describe it.
type device struct {
	userAgent string
	client    map[string]any
	weight    int
}

// devices are weighted like the visitors of a site in India and the Gulf.
var devices = []device{
	{"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36",
		map[string]any{"os": "Android 16", "model": "Pixel 9", "screen": "412x915", "touch": true, "cpu_cores": 8, "memory_gb": 8}, 22},
	{"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/29.0 Chrome/141.0.0.0 Mobile Safari/537.36",
		map[string]any{"os": "Android 15", "model": "SM-S931B", "screen": "384x832", "touch": true, "cpu_cores": 8, "memory_gb": 8}, 12},
	{"Mozilla/5.0 (iPhone; CPU iPhone OS 26_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.2 Mobile/15E148 Safari/604.1",
		map[string]any{"os": "iOS 26.2", "screen": "393x852", "touch": true, "cpu_cores": 6}, 20},
	{"Mozilla/5.0 (iPad; CPU OS 26_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Mobile/15E148 Safari/604.1",
		map[string]any{"os": "iPadOS 26.1", "screen": "820x1180", "touch": true}, 4},
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36",
		map[string]any{"os": "Windows 11", "screen": "1920x1080", "touch": false, "cpu_cores": 12, "memory_gb": 16}, 20},
	{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/143.0.0.0",
		map[string]any{"os": "Windows 10", "screen": "1366x768", "touch": false, "cpu_cores": 4, "memory_gb": 8}, 8},
	{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Safari/605.1.15",
		map[string]any{"os": "macOS", "screen": "1512x982", "touch": false, "cpu_cores": 10, "memory_gb": 16}, 9},
	{"Mozilla/5.0 (X11; Linux x86_64; rv:146.0) Gecko/20100101 Firefox/146.0",
		map[string]any{"os": "Linux", "screen": "2560x1440", "touch": false, "cpu_cores": 16, "memory_gb": 32}, 3},
	{"curl/8.17.0", nil, 2},
}

// places are where they are: a country as a CDN reports it, a time zone and
// a language.
type place struct {
	country, timezone, language string
	weight                      int
}

var places = []place{
	{"IN", "Asia/Kolkata", "en-IN,en;q=0.9,hi;q=0.8", 55},
	{"AE", "Asia/Dubai", "en-AE,en;q=0.9,ar;q=0.8", 12},
	{"GB", "Europe/London", "en-GB,en;q=0.9", 9},
	{"US", "America/New_York", "en-US,en;q=0.9", 9},
	{"SG", "Asia/Singapore", "en-SG,en;q=0.9,zh;q=0.7", 6},
	{"CA", "America/Toronto", "en-CA,en;q=0.9,fr;q=0.6", 4},
	{"AU", "Australia/Sydney", "en-AU,en;q=0.9", 3},
	{"DE", "Europe/Berlin", "de-DE,de;q=0.9,en;q=0.8", 2},
}

// question returns something to ask, with numbers of its own so that the
// answers differ.
func question() string {
	n := func(lo, hi int) int { return lo + rand.IntN(hi-lo+1) }
	switch rand.IntN(10) {
	case 0, 1:
		return fmt.Sprintf("What is %d * %d?", n(2, 99), n(2, 99))
	case 2:
		return fmt.Sprintf("What is %d%% of %d,%03d?", n(1, 40), n(1, 99), n(0, 999))
	case 3:
		return fmt.Sprintf("If a flat costs %d,%03d,000 and I pay %d%% down, how much is left?", n(1, 30), n(0, 999), n(10, 40))
	case 4:
		return []string{"What time is it now?", "What day is it today?", "What is the date today?"}[rand.IntN(3)]
	default:
		return []string{
			"How does llmtrace store the cost of a call?",
			"What is a span in a trace?",
			"Why are my traces missing in MongoDB?",
			"How do I trace a tool call?",
			"What does the metadata block hold?",
			"How much does tracing slow down a request?",
			"How do I see the costs per user?",
			"What happens when MongoDB is down?",
			"Can I hide personal data from the traces?",
			"How do I trace calls to Anthropic models?",
		}[rand.IntN(10)]
	}
}

func pick[T any](items []T, weight func(T) int) T {
	total := 0
	for _, item := range items {
		total += weight(item)
	}
	n := rand.IntN(total)
	for _, item := range items {
		if n -= weight(item); n < 0 {
			return item
		}
	}
	return items[len(items)-1]
}
