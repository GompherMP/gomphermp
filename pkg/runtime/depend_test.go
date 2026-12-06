package runtime

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

func TestDepConstructorsAndMerge(t *testing.T) {
	var x int
	if d := In(&x); d.kind != DepIn || d.addr != uintptr(unsafe.Pointer(&x)) || d.keepAlive == nil {
		t.Fatalf("In() = %+v", d)
	}
	if d := Out(&x); d.kind != DepOut {
		t.Fatalf("Out() kind = %d, want DepOut", d.kind)
	}
	if d := InOut(&x); d.kind != DepInOut {
		t.Fatalf("InOut() kind = %d, want DepInOut", d.kind)
	}

	addr := uintptr(unsafe.Pointer(&x))
	deps := dedupeDeps([]Dep{
		{addr: addr, kind: DepIn},
		{addr: addr, kind: DepOut},
		{addr: addr, kind: DepIn},
	})
	if len(deps) != 1 || deps[0].kind != DepInOut {
		t.Fatalf("dedupeDeps = %+v, want one DepInOut", deps)
	}
}

func TestDep_RAW(t *testing.T) {
	var x, result int
	_ = result
	Taskgroup(func(g *TaskScope) {
		g.TaskWithDepend([]Dep{Out(&x)}, func(*TaskScope) {
			time.Sleep(2 * time.Millisecond)
			x = 99
		})
		g.TaskWithDepend([]Dep{In(&x)}, func(*TaskScope) {
			result = x
		})
	})
	if result != 99 {
		t.Fatalf("reader saw x=%d, want 99", result)
	}
}

func TestDep_WAR(t *testing.T) {
	x := 5
	readDone := 0
	writerSawReader := 0
	Taskgroup(func(g *TaskScope) {
		g.TaskWithDepend([]Dep{In(&x)}, func(*TaskScope) {
			if x != 5 {
				t.Errorf("reader saw x=%d, want 5", x)
			}
			readDone = 1
		})
		g.TaskWithDepend([]Dep{Out(&x)}, func(*TaskScope) {
			if readDone != 1 {
				t.Errorf("writer ran before reader")
			}
			writerSawReader = 1
			x = 10
		})
	})
	if writerSawReader != 1 || x != 10 {
		t.Fatalf("WAR ordering failed: writerSawReader=%d x=%d", writerSawReader, x)
	}
}

func TestDep_WAW(t *testing.T) {
	var x int
	Taskgroup(func(g *TaskScope) {
		g.TaskWithDepend([]Dep{Out(&x)}, func(*TaskScope) {
			time.Sleep(3 * time.Millisecond)
			x = 1
		})
		g.TaskWithDepend([]Dep{Out(&x)}, func(*TaskScope) {
			x = 2
		})
	})
	if x != 2 {
		t.Fatalf("x=%d, want 2 (second writer last)", x)
	}
}

func TestDep_Diamond(t *testing.T) {
	var x, y, z1, z2, sum int
	Taskgroup(func(g *TaskScope) {
		g.TaskWithDepend([]Dep{Out(&x), Out(&y)}, func(*TaskScope) {
			x = 1
			y = 2
		})
		g.TaskWithDepend([]Dep{In(&x), Out(&z1)}, func(*TaskScope) {
			time.Sleep(time.Millisecond)
			z1 = x * 10
		})
		g.TaskWithDepend([]Dep{In(&y), Out(&z2)}, func(*TaskScope) {
			time.Sleep(time.Millisecond)
			z2 = y * 10
		})
		g.TaskWithDepend([]Dep{In(&z1), In(&z2), Out(&sum)}, func(*TaskScope) {
			sum = z1 + z2
		})
	})
	if sum != 30 {
		t.Fatalf("diamond sum=%d, want 30", sum)
	}
}

func TestDep_DuplicateAddressNoSelfDeadlock(t *testing.T) {
	var x int
	r := runWithTimeout(t, 5*time.Second, "duplicate deps", func() {
		Taskgroup(func(g *TaskScope) {
			g.TaskWithDepend([]Dep{In(&x), Out(&x), InOut(&x), In(&x)}, func(*TaskScope) {
				x = 7
			})
		})
	})
	if r != nil {
		t.Fatalf("duplicate deps panicked: %v", r)
	}
	if x != 7 {
		t.Fatalf("x=%d, want 7", x)
	}
}

func TestDep_ParentChildSameAddressNoDeadlock(t *testing.T) {
	var x int
	r := runWithTimeout(t, 5*time.Second, "parent-child deps", func() {
		Taskgroup(func(g *TaskScope) {
			g.TaskWithDepend([]Dep{Out(&x)}, func(ts *TaskScope) {
				ts.Taskgroup(func(gg *TaskScope) {
					gg.TaskWithDepend([]Dep{Out(&x)}, func(*TaskScope) {
						x++
					})
				})
				x++
			})
		})
	})
	if r != nil {
		t.Fatalf("parent-child deps panicked: %v", r)
	}
	if x != 2 {
		t.Fatalf("x=%d, want 2", x)
	}
}

func TestDep_ConcurrentGroupsSameAddressIndependent(t *testing.T) {
	var x int
	entered := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	r := runWithTimeout(t, 5*time.Second, "independent groups", func() {
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				Taskgroup(func(g *TaskScope) {
					g.TaskWithDepend([]Dep{Out(&x)}, func(*TaskScope) {
						close(entered[i])
						other := entered[1-i]
						<-other
					})
				})
			}()
		}
		wg.Wait()
	})
	if r != nil {
		t.Fatalf("independent taskgroups serialized: %v", r)
	}
}

func TestDep_PanicStillReleasesSuccessors(t *testing.T) {
	var x int
	var successorRan atomic.Int32
	r := runWithTimeout(t, 5*time.Second, "dep panic", func() {
		Taskgroup(func(g *TaskScope) {
			g.TaskWithDepend([]Dep{Out(&x)}, func(*TaskScope) {
				panic("dep-boom")
			})
			g.TaskWithDepend([]Dep{In(&x)}, func(*TaskScope) {
				successorRan.Add(1)
			})
		})
	})
	if r != "dep-boom" {
		t.Fatalf("recovered %v, want dep-boom", r)
	}
	if successorRan.Load() != 1 {
		t.Fatalf("successor did not run after predecessor panic")
	}
}

func TestDep_RepeatedInTasksArePruned(t *testing.T) {
	root := NewTaskScope()
	var x int
	for i := 0; i < 500; i++ {
		root.TaskWithDepend([]Dep{In(&x)}, func(*TaskScope) {
			_ = x
		})
		root.Taskwait()
	}
	root.waitSubtree()

	addr := uintptr(unsafe.Pointer(&x))
	root.depMu.Lock()
	e := root.deps[addr]
	root.depMu.Unlock()
	if e != nil && (e.writer != nil || len(e.readers) != 0) {
		t.Fatalf("dep entry not pruned: writer=%v readers=%d", e.writer, len(e.readers))
	}
}

func TestDep_InOutChainSerializesNonAtomicCounter(t *testing.T) {
	const n = 200
	counter := 0
	Taskgroup(func(g *TaskScope) {
		for i := 0; i < n; i++ {
			g.TaskWithDepend([]Dep{InOut(&counter)}, func(*TaskScope) {
				v := counter
				v++
				counter = v
			})
		}
	})
	if counter != n {
		t.Fatalf("counter=%d, want %d (dependency serialization broken)", counter, n)
	}
}

func TestDep_MultipleTokens(t *testing.T) {
	var x, y, result int
	Taskgroup(func(g *TaskScope) {
		g.TaskWithDepend([]Dep{Out(&x)}, func(*TaskScope) {
			time.Sleep(2 * time.Millisecond)
			x = 10
		})
		g.TaskWithDepend([]Dep{Out(&y)}, func(*TaskScope) {
			time.Sleep(3 * time.Millisecond)
			y = 20
		})
		g.TaskWithDepend([]Dep{In(&x), In(&y)}, func(*TaskScope) {
			result = x + y
		})
	})
	if result != 30 {
		t.Fatalf("result=%d, want 30", result)
	}
}

func TestDep_ReadersRunConcurrently(t *testing.T) {
	var x int
	r1 := make(chan struct{})
	r2 := make(chan struct{})
	r := runWithTimeout(t, 5*time.Second, "concurrent readers", func() {
		Taskgroup(func(g *TaskScope) {
			g.TaskWithDepend([]Dep{Out(&x)}, func(*TaskScope) { x = 1 })
			g.TaskWithDepend([]Dep{In(&x)}, func(*TaskScope) {
				close(r1)
				<-r2
			})
			g.TaskWithDepend([]Dep{In(&x)}, func(*TaskScope) {
				close(r2)
				<-r1
			})
		})
	})
	if r != nil {
		t.Fatalf("readers were serialized: %v", r)
	}
}
