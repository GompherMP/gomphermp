package runtime

import (
	"math"
	"sync"
	"sync/atomic"
)

// cacheLineSize is the padding unit used to keep independently written fields
// out of the same cache line. It matches the line size of every architecture
// GompherMP currently targets.
const cacheLineSize = 64

// workState is a cache-line-padded block of state owned by exactly one
// worksharing-construct invocation. Because a *Thread carries a monotonically
// increasing workSeq per construct, back-to-back nowait constructs get distinct
// state and can never trample one another.
type workState struct {
	_ [cacheLineSize]byte

	counter    atomic.Int64
	singleFlag atomic.Int32

	_ [cacheLineSize - 8 - 8 - 4]byte
}

// Team is the execution context shared by every thread of one parallel region.
// All runtime state lives here; nothing is looked up from the goroutine, which
// is what removes the old goroutine-local maps entirely.
type Team struct {
	size int

	barrier *teamBarrier
	root    *TaskScope

	workMu     sync.Mutex
	workBase   int
	workStates []*workState

	// progress[id] holds the number of worksharing constructs thread id has
	// completed. The barrier uses it to recycle work-state slots safely.
	progress []atomic.Int64

	panicMu    sync.Mutex
	firstPanic any
	hasPanic   bool
}

func newTeam(size int) *Team {
	if size < 1 {
		size = 1
	}
	tm := &Team{
		size:     size,
		progress: make([]atomic.Int64, size),
	}
	tm.barrier = newTeamBarrier(size, tm.resetWorkStates)
	tm.root = &TaskScope{team: tm}
	return tm
}

// nextSeq reserves the next worksharing-construct slot for t. It also publishes
// progress so a barrier can safely discard slot state that no thread can reach
// any longer.
func (t *Thread) nextSeq() int {
	seq := t.workSeq
	t.workSeq++
	if t.team != nil && t.id >= 0 && t.id < len(t.team.progress) {
		t.team.progress[t.id].Store(int64(t.workSeq))
	}
	return seq
}

// getWorkState returns the dedicated, cache-line-padded state for construct
// sequence seq. seq values are allocated independently per thread but advance
// in lockstep across a valid team, so all team members resolve the same slot.
func (tm *Team) getWorkState(seq int) *workState {
	tm.workMu.Lock()
	idx := seq - tm.workBase
	if idx < 0 {
		idx = 0
	}
	for len(tm.workStates) <= idx {
		tm.workStates = append(tm.workStates, &workState{})
	}
	ws := tm.workStates[idx]
	tm.workMu.Unlock()
	return ws
}

// resetWorkStates runs inside the barrier's critical section when the last
// thread arrives. At that point every thread has finished the same set of
// constructs, so all prior slots are dead and the next construct can start at
// index zero again. This bounds memory for regions that loop over many nowait
// constructs.
func (tm *Team) resetWorkStates() {
	var max int64
	for i := range tm.progress {
		if v := tm.progress[i].Load(); v > max {
			max = v
		}
	}
	tm.workMu.Lock()
	tm.workBase = int(max)
	for i := range tm.workStates {
		tm.workStates[i] = nil
	}
	tm.workStates = tm.workStates[:0]
	tm.workMu.Unlock()
}

func (tm *Team) capturePanic(v any) {
	tm.panicMu.Lock()
	if !tm.hasPanic {
		tm.firstPanic = v
		tm.hasPanic = true
	}
	tm.panicMu.Unlock()
	tm.barrier.poison()
}

func (tm *Team) panicValue() (any, bool) {
	tm.panicMu.Lock()
	defer tm.panicMu.Unlock()
	return tm.firstPanic, tm.hasPanic
}

// runWorker is the single entry point for every thread of a team. It records a
// panic, poisons the barrier so peers wake up instead of deadlocking, and
// always signals completion.
func (tm *Team) runWorker(t *Thread, body func(*Thread), wg *sync.WaitGroup) {
	defer wg.Done()
	defer func() {
		if r := recover(); r != nil {
			tm.capturePanic(r)
		}
	}()
	body(t)
}

// Parallel runs body on numThreads threads. The calling goroutine is always
// thread 0 and participates directly, so a one-thread region costs no extra
// goroutine at all. Additional threads come from the elastic idle pool, or are
// spawned on demand when that pool is exhausted by a concurrent region.
//
// Parallel drains every task spawned in the team's root TaskScope before it
// returns, and re-panics the first panic captured by any worker.
func Parallel(numThreads int, body func(*Thread)) {
	defer startTraceRegion("gompher:parallel").end()
	if numThreads <= 0 {
		numThreads = PoolSize()
	}
	if numThreads < 1 {
		numThreads = 1
	}

	tm := newTeam(numThreads)
	var wg sync.WaitGroup
	wg.Add(numThreads)

	// Start the helper threads first. A body may reach a barrier immediately;
	// the peers must already be on their way there before thread 0 blocks.
	for tid := 1; tid < numThreads; tid++ {
		defaultPool.submit(&poolJob{
			team: tm,
			tid:  tid,
			body: body,
			wg:   &wg,
		})
	}

	// Thread 0 is the caller: no extra goroutine and no pool round trip.
	tm.runWorker(&Thread{team: tm, id: 0, nthreads: numThreads}, body, &wg)

	wg.Wait()

	if _, panicked := tm.panicValue(); !panicked {
		// Tasks can outlive the worker that spawned them; the region is not
		// finished until its whole task subtree is.
		tm.root.waitSubtree()
	}
	if p, panicked := tm.panicValue(); panicked {
		panic(p)
	}
}

// ParallelIf is Parallel gated by cond. When cond is false the body runs
// sequentially in a one-thread team, but still drains its root TaskScope.
func ParallelIf(cond bool, numThreads int, body func(*Thread)) {
	if !cond {
		runSequential(body)
		return
	}
	Parallel(numThreads, body)
}

func runSequential(body func(*Thread)) {
	tm := newTeam(1)
	var wg sync.WaitGroup
	wg.Add(1)
	tm.runWorker(&Thread{team: tm, id: 0, nthreads: 1}, body, &wg)
	wg.Wait()
	if _, panicked := tm.panicValue(); !panicked {
		tm.root.waitSubtree()
	}
	if p, panicked := tm.panicValue(); panicked {
		panic(p)
	}
}

// runNestedSerialized implements OpenMP's default nested-disabled semantics.
// It uses a brand-new one-thread Team and TaskScope, so the outer *Thread and
// *Team are never touched.
func runNestedSerialized(body func(*Thread)) {
	runSequential(body)
}

// Thread is the explicit handle passed to a parallel region's body. It replaces
// every piece of goroutine-local state from the previous runtime: ID, team size,
// barrier, task scope and worksharing state are all reachable from this value.
//
// Every method is nil-safe. A nil *Thread behaves like a one-thread sequential
// execution with no barrier, which lets code call it outside a parallel region.
type Thread struct {
	team     *Team
	id       int
	nthreads int
	workSeq  int
}

// ID returns the thread's index in [0, NumThreads). A nil Thread has ID 0.
func (t *Thread) ID() int {
	if t == nil {
		return 0
	}
	return t.id
}

// NumThreads returns the size of the team. A nil Thread reports 1.
func (t *Thread) NumThreads() int {
	if t == nil || t.nthreads < 1 {
		return 1
	}
	return t.nthreads
}

// TaskScope returns the team's root task scope. A nil Thread returns nil.
func (t *Thread) TaskScope() *TaskScope {
	if t == nil || t.team == nil {
		return nil
	}
	return t.team.root
}

// Parallel nests a parallel region. Nested parallelism is serialized into a
// fresh virtual one-thread Team, mirroring OpenMP's nested-disabled default.
func (t *Thread) Parallel(numThreads int, body func(*Thread)) {
	runNestedSerialized(body)
}

// ParallelIf is the conditional form of Thread.Parallel. Both branches still
// serialize, because nesting itself is disabled; the body always runs.
func (t *Thread) ParallelIf(cond bool, numThreads int, body func(*Thread)) {
	runNestedSerialized(body)
}

// poisonPanic mirrors a panic into the team and re-raises it.
func (t *Thread) poisonPanic() {
	if r := recover(); r != nil {
		if t != nil && t.team != nil {
			t.team.capturePanic(r)
		}
		panic(r)
	}
}

// Barrier waits for every team member and drains the team's root task subtree.
// If another thread panics, the barrier is poisoned and returns immediately so
// no peer can be left waiting forever.
func (t *Thread) Barrier() {
	defer startTraceRegion("gompher:barrier").end()
	if t == nil || t.team == nil {
		return
	}
	t.team.root.waitSubtree()
	t.team.barrier.wait()
}

// Schedule selects the iteration-distribution policy of For.
type Schedule uint8

const (
	// ScheduleStatic assigns contiguous blocks (or round-robin chunks when
	// chunkSize > 0) up front.
	ScheduleStatic Schedule = iota
	// ScheduleDynamic hands chunks out on demand.
	ScheduleDynamic
	// ScheduleGuided hands out decreasing chunks, starting near
	// remaining/(2*teamSize) and shrinking to minChunk.
	ScheduleGuided
)

// For is a worksharing loop. Every thread calls it with the same iteration
// space and schedule; each receives half-open [start, end) ranges, never
// individual iterations. It ends with an implicit barrier unless nowait is
// true. A nil Thread runs the whole space sequentially.
func (t *Thread) For(iterations int, sched Schedule, chunkSize int, nowait bool, body func(start, end int)) {
	defer startTraceRegion("gompher:for").end()
	if t == nil || t.team == nil {
		if iterations > 0 {
			body(0, iterations)
		}
		return
	}
	defer t.poisonPanic()

	ws := t.team.getWorkState(t.nextSeq())
	switch sched {
	case ScheduleDynamic:
		ws.forEachDynamic(iterations, chunkSize, body)
	case ScheduleGuided:
		ws.forEachGuided(iterations, chunkSize, t.NumThreads(), body)
	default:
		if chunkSize <= 0 {
			ws.forEachStaticBlock(iterations, t.ID(), t.NumThreads(), body)
		} else {
			ws.forEachStaticChunked(iterations, chunkSize, t.ID(), t.NumThreads(), body)
		}
	}

	if !nowait {
		t.Barrier()
	}
}

func (ws *workState) forEachStaticBlock(iterations, id, n int, body func(start, end int)) {
	if iterations <= 0 || id < 0 || id >= n {
		return
	}
	block := iterations / n
	rem := iterations % n
	start := id * block
	end := start + block
	if id < rem {
		start += id
		end = start + block + 1
	} else {
		start += rem
		end = start + block
	}
	if start < end {
		body(start, end)
	}
}

func (ws *workState) forEachStaticChunked(iterations, chunkSize, id, n int, body func(start, end int)) {
	if iterations <= 0 || chunkSize <= 0 || id < 0 || id >= n {
		return
	}
	numChunks := iterations / chunkSize
	if iterations%chunkSize != 0 {
		numChunks++
	}
	for chunk := id; chunk < numChunks; {
		start := chunk * chunkSize // chunk < numChunks => product <= iterations
		end := iterations
		if chunkSize < iterations-start {
			end = start + chunkSize
		}
		body(start, end)
		if n >= numChunks-chunk {
			break
		}
		chunk += n
	}
}

func (ws *workState) forEachDynamic(iterations, chunkSize int, body func(start, end int)) {
	if iterations <= 0 {
		return
	}
	if chunkSize <= 0 {
		chunkSize = 1
	}
	total := int64(iterations)
	chunk := int64(chunkSize)
	for {
		cur := ws.counter.Load()
		if cur < 0 || cur >= total {
			return
		}
		// Bounding the CAS target by total keeps every stored counter value
		// representable: no sequence of claims can ever wrap around.
		end := total
		if chunk < total-cur {
			end = cur + chunk
		}
		if ws.counter.CompareAndSwap(cur, end) {
			body(int(cur), int(end))
			if end >= total {
				return
			}
		}
	}
}

func (ws *workState) forEachGuided(iterations, minChunk, n int, body func(start, end int)) {
	if iterations <= 0 {
		return
	}
	if minChunk <= 0 {
		minChunk = 1
	}
	if n < 1 {
		n = 1
	}
	divisor := n
	if divisor > math.MaxInt/2 {
		divisor = math.MaxInt
	} else {
		divisor *= 2
	}
	total := int64(iterations)
	min := int64(minChunk)
	d := int64(divisor)
	for {
		cur := ws.counter.Load()
		if cur < 0 || cur >= total {
			return
		}
		remaining := total - cur
		chunk := remaining / d
		if remaining%d != 0 {
			chunk++ // ceil(remaining / (2*teamSize)), overflow-free
		}
		if chunk < min {
			chunk = min
		}
		if chunk <= 0 {
			chunk = 1
		}
		end := total
		if chunk < remaining {
			end = cur + chunk
		}
		if ws.counter.CompareAndSwap(cur, end) {
			body(int(cur), int(end))
		}
	}
}

// Sections is a worksharing construct that executes every supplied block
// exactly once across the team. It ends with an implicit barrier unless nowait.
// A nil Thread runs the blocks sequentially.
func (t *Thread) Sections(nowait bool, sections ...func()) {
	defer startTraceRegion("gompher:sections").end()
	if t == nil || t.team == nil {
		for _, s := range sections {
			s()
		}
		return
	}
	defer t.poisonPanic()

	ws := t.team.getWorkState(t.nextSeq())
	total := int64(len(sections))
	for {
		idx := ws.counter.Add(1) - 1
		if idx < 0 || idx >= total {
			break
		}
		sections[idx]()
	}
	if !nowait {
		t.Barrier()
	}
}

// Single runs body on exactly one team member and ends with an implicit
// barrier unless nowait. Election is a CAS on this construct's private flag.
func (t *Thread) Single(nowait bool, body func()) {
	defer startTraceRegion("gompher:single").end()
	if t == nil || t.team == nil {
		body()
		return
	}
	defer t.poisonPanic()

	ws := t.team.getWorkState(t.nextSeq())
	if ws.singleFlag.CompareAndSwap(0, 1) {
		body()
	}
	if !nowait {
		t.Barrier()
	}
}

// Master runs body only on thread 0. There is no implicit barrier.
func (t *Thread) Master(body func()) {
	if t == nil || t.id == 0 {
		body()
	}
}

// Task spawns an asynchronous child task in the thread's task scope.
func (t *Thread) Task(body func(ts *TaskScope)) {
	t.TaskScope().Task(body)
}

// TaskIf conditionally spawns a task. When cond is false body runs
// synchronously inside a fresh child scope, and that scope's tasks are drained
// before returning.
func (t *Thread) TaskIf(cond bool, body func(ts *TaskScope)) {
	t.TaskScope().TaskIf(cond, body)
}

// TaskWithDepend spawns a task ordered by data-flow dependencies.
func (t *Thread) TaskWithDepend(deps []Dep, body func(ts *TaskScope)) {
	t.TaskScope().TaskWithDepend(deps, body)
}

// TaskWithDependIf conditionally spawns a dependency-ordered task.
func (t *Thread) TaskWithDependIf(cond bool, deps []Dep, body func(ts *TaskScope)) {
	t.TaskScope().TaskWithDependIf(cond, deps, body)
}

// Taskwait waits for the direct child tasks of the thread's task scope.
func (t *Thread) Taskwait() {
	t.TaskScope().Taskwait()
}

// Taskgroup runs body in a child scope and waits for its entire subtree.
func (t *Thread) Taskgroup(body func(ts *TaskScope)) {
	t.TaskScope().Taskgroup(body)
}

// Taskloop partitions [0, iterations) into grainsize chunks executed as tasks.
// Unless nogroup is true it wraps them in an implicit taskgroup.
func (t *Thread) Taskloop(iterations, grainsize int, nogroup bool, body func(start, end int)) {
	t.TaskScope().Taskloop(iterations, grainsize, nogroup, body)
}
