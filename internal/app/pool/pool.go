// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

// Package pool runs a fixed number of workers over a list of indexes, for the
// use cases that transfer or render many items at once.
package pool

import (
	"context"
	"sync"

	"github.com/altessa-s/snctl/internal/port"
)

// Each runs do for every index from 0 to n-1, jobs at a time (port.DefaultJobs
// for jobs <= 0), and returns once every claimed index is done. It stops
// handing out indexes once ctx ends; pass a context without cancellation to
// claim every index regardless. do reports its own outcome, so one failure
// does not stop the others. The workers are plain goroutines: a panic in do
// crashes the program at once, with its own value and stack.
func Each(ctx context.Context, n, jobs int, do func(i int)) {
	work := make(chan int)

	var wg sync.WaitGroup
	for range min(port.Jobs(jobs), max(1, n)) {
		wg.Go(func() {
			for i := range work {
				do(i)
			}
		})
	}

	for i := range n {
		if ctx.Err() != nil {
			break
		}

		work <- i
	}

	close(work)
	wg.Wait()
}
