package service

import (
	"strconv"
	"testing"
)

func TestPopMatchingSamplesAcrossMatchingCategories(t *testing.T) {
	pool := NewDistributionPool()
	for i := 0; i < 200; i++ {
		category := "regular"
		if i%2 == 0 {
			category = "exclusive"
		}
		pool.Push(&PoolEntry{
			FileID:     strconv.Itoa(i),
			Categories: []string{category},
		})
	}

	seen := map[string]bool{}
	for range 50 {
		entry := pool.PopMatching(func(*PoolEntry) bool { return true })
		if entry == nil {
			t.Fatal("matching pool entry missing")
		}
		seen[entry.Categories[0]] = true
	}
	if !seen["regular"] || !seen["exclusive"] {
		t.Fatalf("pool should sample both matching categories, got %v", seen)
	}
}
