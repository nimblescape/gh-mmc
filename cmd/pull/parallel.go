package pull

import "sync"

// runInOrder runs job for the indexes 0 to n-1, up to jobs of them at the same time, and passes the lines they return
// to output in the order of the indexes. A line is passed on as soon as it and all lines before it are returned, so that
// the output is the same as if the jobs ran one after the other. runInOrder returns after the last line is passed on,
// i.e. after every job is done.
func runInOrder(n, jobs int, job func(i int) string, output func(line string)) {
	if jobs < 1 {
		jobs = 1
	}

	lines := make([]chan string, n)
	for i := range lines {
		lines[i] = make(chan string, 1)
	}

	// The jobs are started in the order of the indexes, so that the next line to pass on is always started first
	go func() {
		slots := make(chan struct{}, jobs)
		for i := range n {
			slots <- struct{}{}
			go func() {
				defer func() { <-slots }()
				lines[i] <- job(i)
			}()
		}
	}()

	for _, line := range lines {
		output(<-line)
	}
}

// parallel runs the functions at the same time and returns when all of them are done
func parallel(fns ...func()) {
	var wg sync.WaitGroup
	for _, fn := range fns {
		wg.Go(fn)
	}
	wg.Wait()
}
