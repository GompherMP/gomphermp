package runtime

import "testing"

func TestBarrier_TopLevelNoop(t *testing.T) {
	// Outside a team there is nothing to synchronize with; this must not block
	// and must not panic.
	Barrier()
}

func TestCritical_NestedDifferentNames(t *testing.T) {
	called := false
	Critical("outer-bench-lock", func() {
		Critical("inner-bench-lock", func() {
			called = true
		})
	})
	if !called {
		t.Fatal("nested critical sections did not run")
	}
}
