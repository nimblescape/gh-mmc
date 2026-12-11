package pull

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunInOrder(t *testing.T) {
	for _, jobs := range []int{0, 1, 3, 8, 50} {
		t.Run("jobs "+strconv.Itoa(jobs), func(t *testing.T) {
			const n = 20
			limit := max(jobs, 1)

			var running, most atomic.Int32
			var mu sync.Mutex
			done := make([]bool, n)

			printed := []string{}
			runInOrder(n, jobs, func(i int) string {
				now := running.Add(1)
				defer running.Add(-1)
				for {
					m := most.Load()
					if now <= m || most.CompareAndSwap(m, now) {
						break
					}
				}
				// Later jobs finish first, so that the lines are returned out of order
				time.Sleep(time.Duration(n-i) * time.Millisecond)
				mu.Lock()
				done[i] = true
				mu.Unlock()
				return strconv.Itoa(i)
			}, func(line string) {
				i, _ := strconv.Atoi(line)
				mu.Lock()
				defer mu.Unlock()
				if !done[i] {
					t.Errorf("line %d printed before its job was done", i)
				}
				printed = append(printed, line)
			})

			if len(printed) != n {
				t.Fatalf("printed %d lines, want %d", len(printed), n)
			}
			for i, line := range printed {
				if line != strconv.Itoa(i) {
					t.Fatalf("line %d is %s, want the lines in the order of the jobs: %v", i, line, printed)
				}
			}
			if m := int(most.Load()); m > limit {
				t.Fatalf("%d jobs ran at the same time, want at most %d", m, limit)
			}
			if limit > 1 && most.Load() < 2 {
				t.Fatalf("the jobs ran one after the other, want up to %d at the same time", limit)
			}
		})
	}
}

func TestRunInOrderWithoutJobs(t *testing.T) {
	runInOrder(0, 8, func(i int) string {
		t.Fatalf("job %d ran, want none", i)
		return ""
	}, func(line string) {
		t.Fatalf("line %q printed, want none", line)
	})
}
