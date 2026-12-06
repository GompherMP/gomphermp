package runtime

import (
	"math"
	"math/rand"
	"sort"
	"sync/atomic"
	"testing"
	"time"
)

func TestTaskgroup_TopLevelWaits(t *testing.T) {
	var counter atomic.Int64
	Taskgroup(func(ts *TaskScope) {
		for i := 0; i < 64; i++ {
			ts.Task(func(*TaskScope) { counter.Add(1) })
		}
	})
	if got := counter.Load(); got != 64 {
		t.Fatalf("counter=%d, want 64", got)
	}
}

func TestTask_ReturnsAsynchronously(t *testing.T) {
	root := NewTaskScope()
	release := make(chan struct{})
	root.Task(func(*TaskScope) { <-release })
	close(release)
	root.waitSubtree()
}

func TestTaskwait_WaitsDirectChildren(t *testing.T) {
	root := NewTaskScope()
	var flags [5]atomic.Int32
	for i := 0; i < 5; i++ {
		i := i
		root.Task(func(*TaskScope) {
			time.Sleep(time.Millisecond)
			flags[i].Store(1)
		})
	}
	root.Taskwait()
	for i := range flags {
		if flags[i].Load() != 1 {
			t.Fatalf("child %d not finished after Taskwait", i)
		}
	}
	root.waitSubtree()
}

func TestTaskwait_PrunesCompletedChildren(t *testing.T) {
	root := NewTaskScope()
	for i := 0; i < 2000; i++ {
		root.Task(func(*TaskScope) {})
		root.Taskwait()
	}
	root.mu.Lock()
	remaining := len(root.children)
	root.mu.Unlock()
	if remaining > 2 {
		t.Fatalf("scope retained %d completed children, want near zero", remaining)
	}
}

func TestTaskgroup_NestedSubtree(t *testing.T) {
	var deep atomic.Int64
	Taskgroup(func(ts *TaskScope) {
		ts.Task(func(ts2 *TaskScope) {
			ts2.Task(func(ts3 *TaskScope) {
				ts3.Task(func(*TaskScope) { deep.Add(1) })
			})
		})
	})
	if deep.Load() != 1 {
		t.Fatalf("deep task ran %d times, want 1", deep.Load())
	}
}

func TestTaskgroup_NestedOnSameGoroutineThenMoreTasks(t *testing.T) {
	var inner, after atomic.Int64
	Taskgroup(func(ts *TaskScope) {
		ts.Taskgroup(func(g *TaskScope) {
			g.Task(func(*TaskScope) { inner.Add(1) })
		})
		if inner.Load() != 1 {
			t.Errorf("inner group returned before its task completed")
		}
		ts.Task(func(*TaskScope) { after.Add(1) })
	})
	if after.Load() != 1 {
		t.Fatalf("task after nested group ran %d times, want 1", after.Load())
	}
}

func TestTaskgroup_RecursiveFibonacci(t *testing.T) {
	withPool(t, 4)

	var fib func(ts *TaskScope, n int) int
	fib = func(ts *TaskScope, n int) int {
		if n < 2 {
			return n
		}
		var a, b int
		ts.Taskgroup(func(g *TaskScope) {
			g.Task(func(c *TaskScope) { a = fib(c, n-1) })
			g.Task(func(c *TaskScope) { b = fib(c, n-2) })
		})
		return a + b
	}

	result := runWithTimeout(t, 20*time.Second, "recursive fib", func() {
		root := NewTaskScope()
		got := fib(root, 18)
		root.waitSubtree()
		if got != 2584 {
			t.Errorf("fib(18)=%d, want 2584", got)
		}
	})
	if result != nil {
		t.Fatalf("recursive fib panicked: %v", result)
	}
}

func TestTaskgroup_RecursiveMergeSort(t *testing.T) {
	withPool(t, 4)

	var ms func(ts *TaskScope, a []int, lo, hi int)
	ms = func(ts *TaskScope, a []int, lo, hi int) {
		if hi-lo <= 64 {
			sort.Ints(a[lo:hi])
			return
		}
		mid := (lo + hi) / 2
		ts.Taskgroup(func(g *TaskScope) {
			g.Task(func(c *TaskScope) { ms(c, a, lo, mid) })
			g.Task(func(c *TaskScope) { ms(c, a, mid, hi) })
		})
		// merge
		tmp := make([]int, 0, hi-lo)
		i, j := lo, mid
		for i < mid && j < hi {
			if a[i] <= a[j] {
				tmp = append(tmp, a[i])
				i++
			} else {
				tmp = append(tmp, a[j])
				j++
			}
		}
		tmp = append(tmp, a[i:mid]...)
		tmp = append(tmp, a[j:hi]...)
		copy(a[lo:hi], tmp)
	}

	data := make([]int, 4096)
	r := rand.New(rand.NewSource(7))
	for i := range data {
		data[i] = r.Intn(100000)
	}
	want := append([]int(nil), data...)
	sort.Ints(want)

	root := NewTaskScope()
	ms(root, data, 0, len(data))
	root.waitSubtree()

	for i := range want {
		if data[i] != want[i] {
			t.Fatalf("merge sort mismatch at %d: got %d want %d", i, data[i], want[i])
		}
	}
}

func TestTaskgroup_PanicPropagates(t *testing.T) {
	var siblingRan atomic.Int32
	r := runWithTimeout(t, 5*time.Second, "taskgroup panic", func() {
		Taskgroup(func(ts *TaskScope) {
			ts.Task(func(*TaskScope) { panic("task-boom") })
			ts.Task(func(*TaskScope) { siblingRan.Add(1) })
		})
	})
	if r != "task-boom" {
		t.Fatalf("recovered %v, want task-boom", r)
	}
	if siblingRan.Load() != 1 {
		t.Fatalf("sibling task did not run after a peer panicked")
	}
}

func TestTask_PanicInsideParallel(t *testing.T) {
	withPool(t, 4)
	r := runWithTimeout(t, 5*time.Second, "task panic in parallel", func() {
		Parallel(4, func(th *Thread) {
			th.Task(func(*TaskScope) { panic("task-in-team") })
			th.Barrier()
		})
	})
	if r != "task-in-team" {
		t.Fatalf("recovered %v, want task-in-team", r)
	}
}

func TestTaskIf(t *testing.T) {
	var ran atomic.Int32
	root := NewTaskScope()
	root.TaskIf(false, func(ts *TaskScope) {
		ran.Add(1)
		if ts == nil {
			t.Errorf("TaskIf passed nil scope")
		}
	})
	if ran.Load() != 1 {
		t.Fatalf("TaskIf(false) ran %d times synchronously, want 1", ran.Load())
	}

	root.TaskIf(true, func(*TaskScope) { ran.Add(1) })
	root.Taskwait()
	if ran.Load() != 2 {
		t.Fatalf("TaskIf(true) total runs=%d, want 2", ran.Load())
	}
	root.waitSubtree()
}

func TestTaskWithDependIfFalseRunsSynchronously(t *testing.T) {
	var ran atomic.Int32
	root := NewTaskScope()
	root.TaskWithDependIf(false, nil, func(*TaskScope) { ran.Add(1) })
	if ran.Load() != 1 {
		t.Fatalf("TaskWithDependIf(false) ran %d times synchronously, want 1", ran.Load())
	}
}

func TestTaskloop_ImplicitGroupWaits(t *testing.T) {
	var done atomic.Int64
	Taskgroup(func(ts *TaskScope) {
		ts.Taskloop(100, 7, false, func(start, end int) {
			done.Add(int64(end - start))
		})
		if got := done.Load(); got != 100 {
			t.Errorf("implicit taskloop group returned with done=%d, want 100", got)
		}
	})
}

func TestTaskloop_NogroupRequiresWait(t *testing.T) {
	var done atomic.Int64
	Taskgroup(func(ts *TaskScope) {
		ts.Taskloop(100, 7, true, func(start, end int) {
			done.Add(int64(end - start))
		})
		ts.Taskwait()
		if got := done.Load(); got != 100 {
			t.Errorf("taskloop after Taskwait done=%d, want 100", got)
		}
	})
}

func TestTaskloop_OverflowGuard(t *testing.T) {
	var calls, bad atomic.Int32
	Taskgroup(func(ts *TaskScope) {
		ts.Taskloop(math.MaxInt, math.MaxInt, false, func(start, end int) {
			calls.Add(1)
			if start != 0 || end != math.MaxInt {
				bad.Add(1)
			}
		})
	})
	if calls.Load() != 1 || bad.Load() != 0 {
		t.Fatalf("calls=%d bad=%d, want 1/0", calls.Load(), bad.Load())
	}
}

func TestTaskloop_InvalidGrainsize(t *testing.T) {
	for _, grainsize := range []int{0, -1, -100} {
		var count atomic.Int64
		Taskgroup(func(ts *TaskScope) {
			ts.Taskloop(10, grainsize, false, func(start, end int) {
				count.Add(int64(end - start))
			})
		})
		if count.Load() != 10 {
			t.Fatalf("grainsize=%d count=%d, want 10", grainsize, count.Load())
		}
	}
}

func TestTask_BoundedWorkerCount(t *testing.T) {
	withPool(t, 4)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		taskScheduler.mu.Lock()
		w := taskScheduler.workers
		taskScheduler.mu.Unlock()
		if w <= PoolSize() {
			break
		}
		time.Sleep(time.Millisecond)
	}

	var count atomic.Int64
	Taskgroup(func(ts *TaskScope) {
		ts.Taskloop(10000, 1, false, func(start, end int) {
			count.Add(int64(end - start))
		})
	})
	if count.Load() != 10000 {
		t.Fatalf("count=%d, want 10000", count.Load())
	}

	taskScheduler.mu.Lock()
	workers := taskScheduler.workers
	queued := len(taskScheduler.queue) - taskScheduler.head
	taskScheduler.mu.Unlock()
	if workers > PoolSize() {
		t.Fatalf("task workers=%d exceeds PoolSize=%d", workers, PoolSize())
	}
	if queued != 0 {
		t.Fatalf("ready queue still holds %d tasks", queued)
	}
}
