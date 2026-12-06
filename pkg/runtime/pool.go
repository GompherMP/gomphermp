package runtime

import (
	"os"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// poolJob is a single parallel-region worker assignment.
type poolJob struct {
	team *Team
	tid  int
	body func(*Thread)
	wg   *sync.WaitGroup
}

// poolWorker is a reusable goroutine. The channel is buffered with capacity 1
// and is never closed: a resized pool signals an idle worker to exit by sending
// a nil job instead. Closing a channel that a concurrent Parallel might still
// send on is the classic use-after-close panic this design avoids.
type poolWorker struct {
	ch chan *poolJob
}

// pool is an elastic idle-worker pool. It has no fixed job channel: callers
// pop a warm worker off the idle stack, and if none is available they simply
// spawn a fresh goroutine. That is what makes concurrent Parallel calls
// deadlock-free - a Parallel never waits for a worker that another region is
// holding.
type pool struct {
	mu     sync.Mutex
	idle   []*poolWorker
	target atomic.Int64
	alive  atomic.Int64 // goroutines owned by this pool (idle + running)
}

var defaultPool = newPool()

// defaultPoolSize resolves the initial worker target from GOMPHER_NUM_THREADS,
// falling back to OMP_NUM_THREADS and finally runtime.GOMAXPROCS(0). Invalid or
// non-positive environment values are ignored.
func defaultPoolSize() int {
	for _, key := range []string{"GOMPHER_NUM_THREADS", "OMP_NUM_THREADS"} {
		if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				return n
			}
		}
	}
	return normalizedPoolSize(goruntime.GOMAXPROCS(0))
}

// newPool creates an empty pool whose target size defaults to defaultPoolSize().
func newPool() *pool {
	p := &pool{}
	p.target.Store(int64(defaultPoolSize()))
	return p
}

func normalizedPoolSize(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

// PoolSize returns the configured maximum number of pool workers. It is safe
// to call concurrently with both Parallel and SetPoolSize.
func PoolSize() int {
	return int(defaultPool.target.Load())
}

// SetPoolSize changes the pool's target size. Values below one are clamped to
// one. Existing workers above the new target are woken and exit cleanly; new
// work spawns workers on demand. The function never closes a channel and is
// safe to call while Parallel regions are running.
func SetPoolSize(n int) {
	n = normalizedPoolSize(n)
	p := defaultPool
	p.target.Store(int64(n))

	p.mu.Lock()
	for len(p.idle) > n {
		last := len(p.idle) - 1
		w := p.idle[last]
		p.idle = p.idle[:last]
		// An idle worker's channel is empty, so this buffered send never
		// blocks. The worker observes nil and returns.
		select {
		case w.ch <- nil:
		default:
			// The worker is between release and receive; it will observe the
			// reduced target on its own and exit. Nothing to do.
		}
	}
	p.mu.Unlock()

	taskScheduler.setTarget(n)
}

// acquire pops a warm worker from the idle stack without blocking. It returns
// nil when the pool has no spare worker.
func (p *pool) acquire() *poolWorker {
	p.mu.Lock()
	n := len(p.idle)
	if n == 0 {
		p.mu.Unlock()
		return nil
	}
	w := p.idle[n-1]
	p.idle[n-1] = nil
	p.idle = p.idle[:n-1]
	p.mu.Unlock()
	return w
}

// release either returns w to the idle stack or reports false so the worker
// exits. The target is read under the same mutex SetPoolSize uses, keeping the
// idle stack and target consistent.
func (p *pool) release(w *poolWorker) bool {
	p.mu.Lock()
	if int64(len(p.idle)) < p.target.Load() {
		p.idle = append(p.idle, w)
		p.mu.Unlock()
		return true
	}
	p.mu.Unlock()
	return false
}

// submit hands a job to a warm worker, or starts a new worker goroutine when
// all warm workers are busy. It never blocks on a shared queue.
func (p *pool) submit(j *poolJob) {
	if w := p.acquire(); w != nil {
		w.ch <- j
		return
	}
	w := &poolWorker{ch: make(chan *poolJob, 1)}
	p.alive.Add(1)
	go p.serve(w)
	w.ch <- j
}

// serve is the lifetime of one pool worker.
func (p *pool) serve(w *poolWorker) {
	defer p.alive.Add(-1)
	for {
		j := <-w.ch
		if j == nil {
			return
		}
		p.run(j)
		if !p.release(w) {
			return
		}
	}
}

// run executes a job. Every worker (including the caller-as-thread-0 path)
// funnels through Team.worker so panic capture and WaitGroup accounting stay in
// exactly one place.
func (p *pool) run(j *poolJob) {
	j.team.runWorker(&Thread{
		team:     j.team,
		id:       j.tid,
		nthreads: j.team.size,
	}, j.body, j.wg)
}
