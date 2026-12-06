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
