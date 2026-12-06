package runtime

import (
	goruntime "runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// withPool sets the pool size for the duration of a test and restores it after.
func withPool(t *testing.T, n int) {
	t.Helper()
	old := PoolSize()
	SetPoolSize(n)
	t.Cleanup(func() { SetPoolSize(old) })
}

// runWithTimeout runs fn in its own goroutine and fails the test if it takes
// longer than d. Any panic is returned to the caller for assertions.
func runWithTimeout(t *testing.T, d time.Duration, name string, fn func()) any {
	t.Helper()
	result := make(chan any, 1)
	go func() {
		defer func() { result <- recover() }()
		fn()
	}()
	select {
	case r := <-result:
		return r
	case <-time.After(d):
		t.Fatalf("%s: timed out (deadlock?)", name)
		return nil
	}
}

func TestPoolSize_DefaultAndClamp(t *testing.T) {
	old := PoolSize()
	defer SetPoolSize(old)

	if PoolSize() < 1 {
		t.Fatalf("default PoolSize() = %d, want >= 1", PoolSize())
	}

	SetPoolSize(0)
	if got := PoolSize(); got != 1 {
		t.Fatalf("after SetPoolSize(0): got %d, want 1", got)
	}
	SetPoolSize(-7)
	if got := PoolSize(); got != 1 {
		t.Fatalf("after SetPoolSize(-7): got %d, want 1", got)
	}
	SetPoolSize(runtimeGOMAXPROCS())
	if got := PoolSize(); got != runtimeGOMAXPROCS() {
		t.Fatalf("after SetPoolSize(GOMAXPROCS): got %d, want %d", got, runtimeGOMAXPROCS())
	}
}

func runtimeGOMAXPROCS() int {
	n := goruntime.GOMAXPROCS(0)
	if n < 1 {
		return 1
	}
	return n
}

func TestSetPoolSize_SettlesWorkers(t *testing.T) {
	withPool(t, 8)

	// Warm the pool with a region that uses every non-caller thread.
	Parallel(8, func(th *Thread) { th.Barrier() })

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && defaultPool.alive.Load() < 7 {
		time.Sleep(time.Millisecond)
	}
	if got := defaultPool.alive.Load(); got < 7 {
		t.Fatalf("warmed pool has %d workers alive, want 7", got)
	}

	SetPoolSize(1)

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		defaultPool.mu.Lock()
		idle := len(defaultPool.idle)
		defaultPool.mu.Unlock()
		if defaultPool.alive.Load() <= 1 && idle <= 1 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	defaultPool.mu.Lock()
	idle := len(defaultPool.idle)
	defaultPool.mu.Unlock()
	t.Fatalf("after SetPoolSize(1): alive=%d idle=%d, want both <= 1",
		defaultPool.alive.Load(), idle)
}

func TestParallel_ConcurrentRegionsNoDeadlock(t *testing.T) {
	withPool(t, 2)

	var wg sync.WaitGroup
	var calls atomic.Int64
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			Parallel(4, func(th *Thread) {
				calls.Add(1)
				th.Barrier()
			})
		}()
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent Parallel calls deadlocked")
	}
	if got, want := calls.Load(), int64(24*4); got != want {
		t.Fatalf("body ran %d times, want %d", got, want)
	}
}

func TestSetPoolSize_ConcurrentWithParallel(t *testing.T) {
	withPool(t, 2)

	var wg sync.WaitGroup
	stop := make(chan struct{})

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				Parallel(4, func(th *Thread) {
					th.Barrier()
				})
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		sizes := []int{1, 4, 8, 2, 3}
		for i := 0; i < 200; i++ {
			select {
			case <-stop:
				return
			default:
			}
			SetPoolSize(sizes[i%len(sizes)])
		}
	}()

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		close(stop)
	case <-time.After(20 * time.Second):
		close(stop)
		t.Fatal("SetPoolSize racing Parallel deadlocked")
	}
}

func TestPoolSize_ConcurrentReadWrite(t *testing.T) {
	withPool(t, 4)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				if PoolSize() < 1 {
					t.Errorf("PoolSize() returned non-positive value")
					return
				}
				if j%50 == 0 {
					SetPoolSize(1 + (i+j)%8)
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestParallel_OneThreadSpawnsNoWorker(t *testing.T) {
	withPool(t, 4)
	before := defaultPool.alive.Load()
	Parallel(1, func(th *Thread) {
		if th.ID() != 0 || th.NumThreads() != 1 {
			t.Errorf("one-thread region got id=%d n=%d", th.ID(), th.NumThreads())
		}
	})
	if got := defaultPool.alive.Load(); got != before {
		t.Fatalf("Parallel(1) changed pool workers from %d to %d", before, got)
	}
}
