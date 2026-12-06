//go:build gompher_trace

package runtime

import (
	"bytes"
	"runtime/trace"
	"sync/atomic"
	"testing"
)

// TestTraceRegionsEmitted verifies that the gompher_trace build actually
// records regions for the parallel/task constructs.
func TestTraceRegionsEmitted(t *testing.T) {
	var buf bytes.Buffer
	if err := trace.Start(&buf); err != nil {
		t.Fatalf("trace.Start: %v", err)
	}

	var counter atomic.Int64
	Parallel(2, func(th *Thread) {
		th.For(16, ScheduleStatic, 0, false, func(start, end int) {
			counter.Add(int64(end - start))
		})
		th.Barrier()
		th.Taskgroup(func(g *TaskScope) {
			g.Task(func(*TaskScope) { counter.Add(1) })
			g.Task(func(*TaskScope) { counter.Add(1) })
		})
		th.Task(func(*TaskScope) { counter.Add(1) })
		th.Taskwait()
	})

	trace.Stop()
	if buf.Len() == 0 {
		t.Fatal("runtime/trace produced no data")
	}
	if got := counter.Load(); got != 16+2*3 {
		t.Fatalf("counter = %d, want %d", got, 16+2*3)
	}
}
