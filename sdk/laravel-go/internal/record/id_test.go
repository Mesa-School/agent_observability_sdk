package record

import (
	"regexp"
	"slices"
	"sync"
	"testing"
)

func TestIDsAreUUIDv7AndSortInCreationOrder(t *testing.T) {
	format := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	ids := make([]string, 20_000) // enough to exhaust the 12-bit counter inside one millisecond
	for i := range ids {
		ids[i] = NewID()
	}
	if !format.MatchString(ids[0]) {
		t.Errorf("%q is not a UUIDv7", ids[0])
	}
	if !slices.IsSorted(ids) {
		t.Error("ids are not in creation order")
	}
}

func TestIDsAreUniqueAcrossGoroutines(t *testing.T) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	seen := map[string]bool{}
	for range 8 {
		wg.Go(func() {
			for range 1000 {
				id := NewID()
				mu.Lock()
				seen[id] = true
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(seen) != 8000 {
		t.Errorf("%d unique ids, want 8000", len(seen))
	}
}
