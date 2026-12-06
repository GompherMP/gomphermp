package runtime

import (
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParallel_ThreadIDsAndCount(t *testing.T) {
	withPool(t, 4)

	var counts [4]atomic.Int32
	var bad atomic.Int32
	Parallel(4, func(th *Thread) {
		id := th.ID()
		if id < 0 || id >= 4 || th.NumThreads() != 4 {
			bad.Add(1)
			return
		}
		counts[id].Add(1)
		if th.TaskScope() == nil {
			bad.Add(1)
		}
	})

	if bad.Load() != 0 {
		t.Fatalf("observed %d invalid thread descriptors", bad.Load())
	}
	for i := range counts {
		if got := counts[i].Load(); got != 1 {
			t.Errorf("thread %d executed %d times, want 1", i, got)
		}
	}
}

func TestParallel_DefaultUsesPoolSize(t *testing.T) {
	withPool(t, 3)

	var total atomic.Int32
	var wrong atomic.Int32
	Parallel(0, func(th *Thread) {
		if th.NumThreads() != 3 {
			wrong.Add(1)
		}
		total.Add(1)
	})
	if total.Load() != 3 || wrong.Load() != 0 {
		t.Fatalf("Parallel(0): total=%d wrong=%d, want 3/0", total.Load(), wrong.Load())
	}
}

func TestParallelIf(t *testing.T) {
	withPool(t, 4)

	var seqCalls atomic.Int32
	ParallelIf(false, 4, func(th *Thread) {
		if th.ID() != 0 || th.NumThreads() != 1 {
			t.Errorf("sequential ParallelIf got id=%d n=%d", th.ID(), th.NumThreads())
		}
		seqCalls.Add(1)
	})
	if seqCalls.Load() != 1 {
		t.Fatalf("ParallelIf(false) ran %d times, want 1", seqCalls.Load())
	}

	var parCalls atomic.Int32
	ParallelIf(true, 4, func(th *Thread) { parCalls.Add(1) })
	if parCalls.Load() != 4 {
		t.Fatalf("ParallelIf(true) ran %d times, want 4", parCalls.Load())
	}
}

func TestParallel_NestedSerializes(t *testing.T) {
	withPool(t, 4)

	var outerCalls, innerCalls atomic.Int32
	var bad atomic.Int32
	Parallel(4, func(outer *Thread) {
		outerCalls.Add(1)
		outer.Parallel(8, func(inner *Thread) {
			innerCalls.Add(1)
			if inner.ID() != 0 || inner.NumThreads() != 1 {
				bad.Add(1)
			}
		})
		outer.ParallelIf(true, 8, func(inner *Thread) {
			if inner.ID() != 0 || inner.NumThreads() != 1 {
				bad.Add(1)
			}
		})
	})

	if outerCalls.Load() != 4 {
		t.Fatalf("outer body ran %d times, want 4", outerCalls.Load())
	}
	if innerCalls.Load() != 4 {
		t.Fatalf("nested body ran %d times, want 4 (one per outer thread)", innerCalls.Load())
	}
	if bad.Load() != 0 {
		t.Fatalf("nested regions did not serialize into one-thread teams")
	}
}

func TestParallel_PanicRepanicsWithoutDeadlock(t *testing.T) {
	withPool(t, 4)
	r := runWithTimeout(t, 5*time.Second, "parallel panic", func() {
		Parallel(4, func(th *Thread) {
			if th.ID() == 1 {
				panic("boom")
			}
			th.Barrier()
		})
	})
	if r != "boom" {
		t.Fatalf("recovered %v, want boom", r)
	}
}

func TestBarrier_Reusable(t *testing.T) {
	withPool(t, 4)
	var phase atomic.Int64
	Parallel(4, func(th *Thread) {
		for i := 0; i < 10; i++ {
			phase.Add(1)
			th.Barrier()
			// All threads must have advanced the phase before any proceeds.
			if got := phase.Load(); got < int64((i+1)*4) {
				t.Errorf("barrier released early: phase=%d after round %d", got, i)
			}
			th.Barrier()
		}
	})
}

func TestBarrier_DrainsRootTasks(t *testing.T) {
	withPool(t, 4)
	var counter atomic.Int64
	Parallel(4, func(th *Thread) {
		for i := 0; i < 25; i++ {
			th.Task(func(ts *TaskScope) { counter.Add(1) })
		}
		th.Barrier()
		if got := counter.Load(); got != 4*25 {
			t.Errorf("after barrier: counter=%d, want %d", got, 4*25)
		}
	})
}

func TestBarrier_SingleThread(t *testing.T) {
	Parallel(1, func(th *Thread) {
		th.Barrier()
		th.Barrier()
	})
}

func TestBarrier_PanicDoesNotDeadlock(t *testing.T) {
	withPool(t, 4)
	r := runWithTimeout(t, 5*time.Second, "barrier panic", func() {
		Parallel(4, func(th *Thread) {
			if th.ID() == 2 {
				panic("barrier-panic")
			}
			th.Barrier()
		})
	})
	if r != "barrier-panic" {
		t.Fatalf("recovered %v, want barrier-panic", r)
	}
}

func TestThread_NilSafe(t *testing.T) {
	var th *Thread
	if th.ID() != 0 || th.NumThreads() != 1 || th.TaskScope() != nil {
		t.Fatal("nil Thread metadata is wrong")
	}
	th.Barrier()

	var ranges [][2]int
	th.For(5, ScheduleDynamic, 2, false, func(s, e int) {
		ranges = append(ranges, [2]int{s, e})
	})
	if len(ranges) != 1 || ranges[0] != [2]int{0, 5} {
		t.Fatalf("nil Thread.For ranges = %v", ranges)
	}

	var sections, singles, masters atomic.Int32
	th.Sections(false, func() { sections.Add(1) }, func() { sections.Add(1) })
	th.Single(false, func() { singles.Add(1) })
	th.Master(func() { masters.Add(1) })
	if sections.Load() != 2 || singles.Load() != 1 || masters.Load() != 1 {
		t.Fatalf("nil Thread worksharing: sections=%d singles=%d masters=%d",
			sections.Load(), singles.Load(), masters.Load())
	}

	var tasks atomic.Int32
	th.Task(func(ts *TaskScope) { tasks.Add(1) })
	th.TaskIf(true, func(ts *TaskScope) { tasks.Add(1) })
	th.Taskwait()
	if tasks.Load() != 2 {
		t.Fatalf("nil Thread tasks = %d, want 2", tasks.Load())
	}
	th.Taskloop(10, 3, false, func(s, e int) {
		for i := s; i < e; i++ {
			tasks.Add(1)
		}
	})
	if tasks.Load() != 12 {
		t.Fatalf("nil Thread taskloop tasks = %d, want 12", tasks.Load())
	}
}

func runForCoverage(t *testing.T, sched Schedule, chunk int) {
	t.Helper()
	withPool(t, 4)
	const iterations = 101
	counts := make([]atomic.Int32, iterations)
	Parallel(4, func(th *Thread) {
		th.For(iterations, sched, chunk, false, func(start, end int) {
			for i := start; i < end; i++ {
				counts[i].Add(1)
			}
		})
	})
	for i := range counts {
		if got := counts[i].Load(); got != 1 {
			t.Fatalf("schedule=%d chunk=%d: iteration %d ran %d times", sched, chunk, i, got)
		}
	}
}

func TestFor_StaticBlock(t *testing.T)    { runForCoverage(t, ScheduleStatic, 0) }
func TestFor_StaticChunked(t *testing.T)  { runForCoverage(t, ScheduleStatic, 7) }
func TestFor_Dynamic(t *testing.T)        { runForCoverage(t, ScheduleDynamic, 1) }
func TestFor_DynamicChunk(t *testing.T)   { runForCoverage(t, ScheduleDynamic, 5) }
func TestFor_Guided(t *testing.T)         { runForCoverage(t, ScheduleGuided, 0) }
func TestFor_GuidedMinChunk(t *testing.T) { runForCoverage(t, ScheduleGuided, 3) }

func TestParallelIfFalseDrainsTasks(t *testing.T) {
	var done atomic.Int32
	ParallelIf(false, 4, func(th *Thread) {
		th.Task(func(*TaskScope) { done.Add(1) })
	})
	if done.Load() != 1 {
		t.Fatalf("ParallelIf(false) returned before its task ran: done=%d", done.Load())
	}
}

func TestFor_ZeroAndNegativeIterationsStillBarrier(t *testing.T) {
	withPool(t, 4)
	var after atomic.Int32
	Parallel(4, func(th *Thread) {
		th.For(0, ScheduleStatic, 0, false, func(s, e int) {
			t.Errorf("body called for zero iterations")
		})
		th.For(-5, ScheduleDynamic, 0, true, func(s, e int) {
			t.Errorf("body called for negative iterations")
		})
		after.Add(1)
	})
	if after.Load() != 4 {
		t.Fatalf("threads past zero-iteration loops = %d, want 4", after.Load())
	}
}

func TestFor_NowaitBackToBack(t *testing.T) {
	withPool(t, 4)
	const rounds = 8
	const n = 40
	var dynamicCount, guidedCount, sectionCount, singleCount atomic.Int64
	Parallel(4, func(th *Thread) {
		for r := 0; r < rounds; r++ {
			th.For(n, ScheduleDynamic, 1, true, func(s, e int) {
				dynamicCount.Add(int64(e - s))
			})
			th.For(n, ScheduleGuided, 1, true, func(s, e int) {
				guidedCount.Add(int64(e - s))
			})
			th.Sections(true,
				func() { sectionCount.Add(1) },
				func() { sectionCount.Add(1) },
			)
			th.Single(true, func() { singleCount.Add(1) })
		}
		th.Barrier()
	})
	if got, want := dynamicCount.Load(), int64(rounds*n); got != want {
		t.Errorf("dynamic nowait count = %d, want %d", got, want)
	}
	if got, want := guidedCount.Load(), int64(rounds*n); got != want {
		t.Errorf("guided nowait count = %d, want %d", got, want)
	}
	if got, want := sectionCount.Load(), int64(rounds*2); got != want {
		t.Errorf("sections nowait count = %d, want %d", got, want)
	}
	if got, want := singleCount.Load(), int64(rounds); got != want {
		t.Errorf("single nowait count = %d, want %d", got, want)
	}
}

func TestFor_OverflowChunks(t *testing.T) {
	withPool(t, 4)

	t.Run("static-chunk-max", func(t *testing.T) {
		var calls atomic.Int32
		var bad atomic.Int32
		Parallel(4, func(th *Thread) {
			th.For(10, ScheduleStatic, math.MaxInt, false, func(s, e int) {
				calls.Add(1)
				if s < 0 || e < s || e > 10 {
					bad.Add(1)
				}
			})
		})
		if calls.Load() != 1 || bad.Load() != 0 {
			t.Fatalf("calls=%d bad=%d, want 1/0", calls.Load(), bad.Load())
		}
	})

	t.Run("static-block-max", func(t *testing.T) {
		var sum atomic.Uint64
		var bad atomic.Int32
		Parallel(4, func(th *Thread) {
			th.For(math.MaxInt, ScheduleStatic, 0, false, func(s, e int) {
				if s < 0 || e < s {
					bad.Add(1)
					return
				}
				sum.Add(uint64(e - s))
			})
		})
		if sum.Load() != uint64(math.MaxInt) || bad.Load() != 0 {
			t.Fatalf("sum=%d bad=%d, want %d/0", sum.Load(), bad.Load(), uint64(math.MaxInt))
		}
	})

	for _, sched := range []Schedule{ScheduleDynamic, ScheduleGuided} {
		t.Run("huge", func(t *testing.T) {
			var calls atomic.Int32
			var bad atomic.Int32
			Parallel(4, func(th *Thread) {
				th.For(math.MaxInt, sched, math.MaxInt, false, func(s, e int) {
					calls.Add(1)
					if s != 0 || e != math.MaxInt {
						bad.Add(1)
					}
				})
			})
			if calls.Load() != 1 || bad.Load() != 0 {
				t.Fatalf("schedule=%d calls=%d bad=%d, want 1/0", sched, calls.Load(), bad.Load())
			}
		})
	}
}

func TestSections_AllOnce(t *testing.T) {
	withPool(t, 4)
	const total = 17
	counts := make([]atomic.Int32, total)
	sections := make([]func(), total)
	for i := 0; i < total; i++ {
		i := i
		sections[i] = func() { counts[i].Add(1) }
	}
	Parallel(4, func(th *Thread) { th.Sections(false, sections...) })
	for i := range counts {
		if got := counts[i].Load(); got != 1 {
			t.Fatalf("section %d ran %d times, want 1", i, got)
		}
	}
}

func TestSections_EmptyStillBarriers(t *testing.T) {
	withPool(t, 4)
	var after atomic.Int32
	Parallel(4, func(th *Thread) {
		th.Sections(false)
		th.Sections(true)
		th.Barrier()
		after.Add(1)
	})
	if after.Load() != 4 {
		t.Fatalf("threads past empty sections = %d, want 4", after.Load())
	}
}

func TestSections_PanicDoesNotDeadlock(t *testing.T) {
	withPool(t, 4)
	r := runWithTimeout(t, 5*time.Second, "sections panic", func() {
		Parallel(4, func(th *Thread) {
			th.Sections(false, func() { panic("section") })
		})
	})
	if r != "section" {
		t.Fatalf("recovered %v, want section", r)
	}
}

func TestSingle_ExactlyOnceAndNowait(t *testing.T) {
	withPool(t, 4)
	var withBarrier, withNowait atomic.Int64
	Parallel(4, func(th *Thread) {
		th.Single(false, func() { withBarrier.Add(1) })
		th.Single(true, func() { withNowait.Add(1) })
		th.Barrier()
	})
	if withBarrier.Load() != 1 {
		t.Fatalf("Single(false) ran %d times, want 1", withBarrier.Load())
	}
	if withNowait.Load() != 1 {
		t.Fatalf("Single(true) ran %d times, want 1", withNowait.Load())
	}
}

func TestSingle_PanicDoesNotDeadlock(t *testing.T) {
	withPool(t, 4)
	r := runWithTimeout(t, 5*time.Second, "single panic", func() {
		Parallel(4, func(th *Thread) {
			th.Single(false, func() { panic("single") })
		})
	})
	if r != "single" {
		t.Fatalf("recovered %v, want single", r)
	}
}

func TestMaster_OnlyThreadZero(t *testing.T) {
	withPool(t, 4)
	var masterCount atomic.Int32
	var bad atomic.Int32
	Parallel(4, func(th *Thread) {
		th.Master(func() {
			masterCount.Add(1)
			if th.ID() != 0 {
				bad.Add(1)
			}
		})
	})
	if masterCount.Load() != 1 || bad.Load() != 0 {
		t.Fatalf("master count=%d bad=%d, want 1/0", masterCount.Load(), bad.Load())
	}
}

func TestCritical_DifferentNamesRunInParallel(t *testing.T) {
	withPool(t, 2)
	enteredA := make(chan struct{})
	enteredB := make(chan struct{})
	r := runWithTimeout(t, 5*time.Second, "critical names", func() {
		Parallel(2, func(th *Thread) {
			switch th.ID() {
			case 0:
				Critical("A", func() {
					close(enteredA)
					<-enteredB
				})
			case 1:
				Critical("B", func() {
					close(enteredB)
					<-enteredA
				})
			}
		})
	})
	if r != nil {
		t.Fatalf("different critical names blocked each other: %v", r)
	}
}

func TestCritical_AnonymousMutualExclusion(t *testing.T) {
	withPool(t, 4)
	counter := 0 // deliberately non-atomic
	const perThread = 500
	Parallel(4, func(th *Thread) {
		for i := 0; i < perThread; i++ {
			Critical("", func() { counter++ })
		}
	})
	if counter != 4*perThread {
		t.Fatalf("anonymous critical counter=%d, want %d", counter, 4*perThread)
	}
}

func TestCritical_NamedMutualExclusion(t *testing.T) {
	withPool(t, 4)
	counter := 0
	const perThread = 500
	Parallel(4, func(th *Thread) {
		for i := 0; i < perThread; i++ {
			Critical("shared", func() { counter++ })
		}
	})
	if counter != 4*perThread {
		t.Fatalf("named critical counter=%d, want %d", counter, 4*perThread)
	}
}

func TestCritical_PanicReleasesLock(t *testing.T) {
	func() {
		defer func() { _ = recover() }()
		Critical("panic-lock", func() { panic("x") })
	}()
	done := false
	Critical("panic-lock", func() { done = true })
	if !done {
		t.Fatal("critical lock was not released after panic")
	}
}

func TestThread_TaskwaitInsideParallel(t *testing.T) {
	withPool(t, 4)
	var flags [4]atomic.Int32
	Parallel(4, func(th *Thread) {
		id := th.ID()
		th.Task(func(ts *TaskScope) {
			time.Sleep(time.Millisecond)
			flags[id].Store(1)
		})
		th.Taskwait()
		if flags[id].Load() != 1 {
			t.Errorf("thread %d: Taskwait returned before its task ran", id)
		}
	})
}

func TestThread_TaskgroupNestedOnSameGoroutine(t *testing.T) {
	withPool(t, 4)
	var outer, inner atomic.Int64
	Parallel(2, func(th *Thread) {
		th.Taskgroup(func(g *TaskScope) {
			g.Task(func(ts *TaskScope) {
				ts.Taskgroup(func(gg *TaskScope) {
					gg.Task(func(*TaskScope) { inner.Add(1) })
				})
				outer.Add(1)
			})
		})
		// A subsequent task after the nested groups must still run to completion.
		th.Taskgroup(func(g *TaskScope) {
			g.Task(func(*TaskScope) { outer.Add(1) })
		})
	})
	if outer.Load() != 4 || inner.Load() != 2 {
		t.Fatalf("outer=%d inner=%d, want 4/2", outer.Load(), inner.Load())
	}
}

func TestParallel_RootTasksDrained(t *testing.T) {
	withPool(t, 4)
	var counter atomic.Int64
	Parallel(4, func(th *Thread) {
		for i := 0; i < 100; i++ {
			th.Task(func(ts *TaskScope) {
				ts.Task(func(*TaskScope) { counter.Add(1) })
				counter.Add(1)
			})
		}
	})
	if got, want := counter.Load(), int64(4*100*2); got != want {
		t.Fatalf("root task drain: counter=%d, want %d", got, want)
	}
}

func TestCritical_ConcurrentNamedIndependent(t *testing.T) {
	withPool(t, 4)
	var a, b atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				Critical("alpha", func() { a.Add(1) })
				Critical("beta", func() { b.Add(1) })
			}
		}()
	}
	wg.Wait()
	if a.Load() != 400 || b.Load() != 400 {
		t.Fatalf("a=%d b=%d, want 400 each", a.Load(), b.Load())
	}
}
