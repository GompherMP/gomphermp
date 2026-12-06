package runtime

import (
	"sync/atomic"
	"testing"
)

func BenchmarkParallel(b *testing.B) {
	n := PoolSize()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Parallel(n, func(*Thread) {})
	}
}

func BenchmarkBarrier(b *testing.B) {
	n := PoolSize()
	if n < 2 {
		n = 2
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Parallel(n, func(th *Thread) { th.Barrier() })
	}
}

func benchmarkFor(b *testing.B, sched Schedule, chunk int) {
	n := PoolSize()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Parallel(n, func(th *Thread) {
			th.For(1024, sched, chunk, false, func(start, end int) {})
		})
	}
}

func BenchmarkForStatic(b *testing.B)  { benchmarkFor(b, ScheduleStatic, 0) }
func BenchmarkForDynamic(b *testing.B) { benchmarkFor(b, ScheduleDynamic, 1) }
func BenchmarkForGuided(b *testing.B)  { benchmarkFor(b, ScheduleGuided, 1) }

func BenchmarkCriticalNamed(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Critical("bench", func() {})
	}
}

func BenchmarkCriticalAnonymous(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Critical("", func() {})
	}
}

func BenchmarkTask(b *testing.B) {
	var counter atomic.Int64
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Taskgroup(func(ts *TaskScope) {
			for j := 0; j < 64; j++ {
				ts.Task(func(*TaskScope) { counter.Add(1) })
			}
		})
	}
}

// BenchmarkTaskRecursive measures recursive divide-and-conquer fanout, the
// workload work-stealing is designed for: every task spawns two children and
// waits for its subtree, so the owner's LIFO end gives cache locality while
// idle workers steal the older sibling subtrees.
func BenchmarkTaskRecursive(b *testing.B) {
	var leaves atomic.Int64
	var rec func(ts *TaskScope, depth int)
	rec = func(ts *TaskScope, depth int) {
		if depth == 0 {
			leaves.Add(1)
			return
		}
		ts.Taskgroup(func(g *TaskScope) {
			g.Task(func(c *TaskScope) { rec(c, depth-1) })
			g.Task(func(c *TaskScope) { rec(c, depth-1) })
		})
	}

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		leaves.Store(0)
		Taskgroup(func(ts *TaskScope) { rec(ts, 10) })
	}
}

func BenchmarkTaskWithDepend(b *testing.B) {
	var value int
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Taskgroup(func(ts *TaskScope) {
			for j := 0; j < 64; j++ {
				ts.TaskWithDepend([]Dep{InOut(&value)}, func(*TaskScope) {
					value++
				})
			}
		})
	}
}

func BenchmarkTaskloop(b *testing.B) {
	var counter atomic.Int64
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Taskgroup(func(ts *TaskScope) {
			ts.Taskloop(1024, 16, false, func(start, end int) {
				counter.Add(int64(end - start))
			})
		})
	}
}
