package tools

import "sync"

// mapOrdered applies fn to every item with a bounded worker pool
// (at most workers goroutines) and returns the results in item
// order. It is the one bounded-parallel-map the search and read
// tools share: callers that need early stopping chunk their input
// and check between chunks.
func mapOrdered[T any](items []string, workers int, fn func(item string) T) []T {
	results := make([]T, len(items))
	if len(items) == 0 {
		return results
	}
	if workers < 1 {
		workers = 1
	}
	if workers > len(items) {
		workers = len(items)
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				results[i] = fn(items[i])
			}
		}()
	}
	for i := range items {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return results
}
