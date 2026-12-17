//go:build !linux

package metrics

import "time"

// Outside Linux, the Load test page shows no CPU and Go's own view of memory.

func processCPU() (time.Duration, bool) { return 0, false }

func hostCPU() (busy, total uint64, ok bool) { return 0, 0, false }

func residentMB() (float64, bool) { return 0, false }
