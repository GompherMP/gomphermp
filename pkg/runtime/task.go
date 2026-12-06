package runtime

import (
	goruntime "runtime"
	"sync"
	"sync/atomic"
)

// taskWorker is the explicit identity of one scheduler worker goroutine. It is
// passed through the run loop, so a task can target its owner's deque without
// ever inspecting goroutine-local state.
type taskWorker struct {
	id    int
	deque *workDeque
	rng   uint64
}

// nextRand advances a per-worker xorshift64 PRNG and returns a value in [0, n).
func (w *taskWorker) nextRand(n int) int {
	if n <= 1 {
		return 0
	}
	x := w.rng
	x ^= x << 13
	x ^= x >> 7
	x ^= x << 17
	w.rng = x
	return int(x % uint64(n))
}

// dequeSnapshot is an immutable view of the scheduler's worker deques. It is
// published with atomic.Pointer and never mutated after publication, so thieves
// can scan it without taking the scheduler mutex.
type dequeSnapshot struct {
	deques []*workDeque
}

// taskSched owns the work-stealing task scheduler. Each scheduler worker has
// its own Chase-Lev deque. Tasks spawned from a worker-owned scope are pushed
// onto that worker's deque (LIFO); thieves and helping waiters steal from the
// FIFO end. A small global injection queue carries work from external callers
// and shared team scopes, and provides fairness.
//
// There are at most PoolSize() scheduler workers. Waiting goroutines help by
// running ready tasks themselves, so a recursive task tree of arbitrary depth
// makes progress with a bounded number of goroutines.
type taskSched struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []*taskNode // global injection queue, FIFO
	head    int
	workers int
	target  int64

	// idle counts goroutines (workers and helping waiters) parked on cond. It
	// is read lock-free by producers as a fast-path wakeup filter.
	idle atomic.Int32

	// deques is guarded by mu for structural changes. Slots are never removed:
	// a retired worker's deque may still receive a late dependency release and
	// must remain stealable. freeSlots holds retired indices for reuse.
	deques    []*workDeque
	freeSlots []int
	dequeSnap atomic.Pointer[dequeSnapshot]
	stealSeq  atomic.Uint64
}

var taskScheduler = newTaskScheduler()

func newTaskScheduler() *taskSched {
	s := &taskSched{target: int64(normalizedPoolSize(goruntime.GOMAXPROCS(0)))}
	s.cond = sync.NewCond(&s.mu)
	return s
}

func (s *taskSched) setTarget(n int) {
	s.mu.Lock()
	s.target = int64(n)
	// Wake idle workers so any that are now above the target can exit.
	s.cond.Broadcast()
	s.ensureWorkersLocked()
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *taskSched) enqueue(n *taskNode) {
	s.mu.Lock()
	s.queue = append(s.queue, n)
	s.ensureWorkersLocked()
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *taskSched) hasWorkLocked() bool {
	return s.head < len(s.queue)
}

// hasAnyWorkLocked reports whether the global queue or any worker deque holds
// work. Deques are read through atomics, so this is safe without owning them.
func (s *taskSched) hasAnyWorkLocked() bool {
	if s.head < len(s.queue) {
		return true
	}
	for _, d := range s.deques {
		if !d.empty() {
			return true
		}
	}
	return false
}

func (s *taskSched) popLocked() *taskNode {
	n := s.queue[s.head]
	s.queue[s.head] = nil
	s.head++
	if s.head == len(s.queue) {
		s.queue = s.queue[:0]
		s.head = 0
	}
	return n
}

// popInject removes one task from the global injection queue.
func (s *taskSched) popInject() *taskNode {
	s.mu.Lock()
	if !s.hasWorkLocked() {
		s.mu.Unlock()
		return nil
	}
	n := s.popLocked()
	s.mu.Unlock()
	return n
}

// tryRunOne pops and runs one ready task. It reports whether any work was
// available. Helpers call exactly this when they would otherwise block. When
// w is non-nil the caller owns that worker's deque and can pop its LIFO end.
func (s *taskSched) tryRunOne(w *taskWorker) bool {
	if w != nil {
		if n := w.deque.popBottom(); n != nil {
			n.run(w)
			return true
		}
	}
	if n := s.popInject(); n != nil {
		n.run(w)
		return true
	}
	if n := s.steal(w); n != nil {
		n.run(w)
		return true
	}
	return false
}

// notify wakes parked workers/helpers when work may have become available.
// The lock-free idle check is safe because every waiter increments idle before
// its final work check: a producer that observes idle == 0 is ordered before
// that increment, hence before the waiter's check, which therefore sees the
// newly published work. A producer that observes idle > 0 broadcasts under the
// mutex, so a waiter cannot slip into Wait without being woken.
func (s *taskSched) notify() {
	if s.idle.Load() == 0 {
		return
	}
	s.mu.Lock()
	if s.idle.Load() > 0 {
		s.cond.Broadcast()
	}
	s.mu.Unlock()
}

// allocDequeLocked returns a worker slot, reusing a retired one when possible.
// The deque object for a slot is stable for the lifetime of the process; a late
// push through a stale scope therefore still lands in a stealable deque.
func (s *taskSched) allocDequeLocked() (int, *workDeque) {
	if n := len(s.freeSlots); n > 0 {
		id := s.freeSlots[n-1]
		s.freeSlots = s.freeSlots[:n-1]
		return id, s.deques[id]
	}
	id := len(s.deques)
	d := newWorkDeque()
	s.deques = append(s.deques, d)
	cp := make([]*workDeque, len(s.deques))
	copy(cp, s.deques)
	s.dequeSnap.Store(&dequeSnapshot{deques: cp})
	return id, d
}

func (s *taskSched) startWorkerLocked() {
	id, d := s.allocDequeLocked()
	s.workers++
	w := &taskWorker{
		id:    id,
		deque: d,
		rng:   uint64(id+1)*0x9e3779b97f4a7c15 | 1,
	}
	go s.worker(w)
}

// ensureWorkersLocked starts workers up to the target, but never more than the
// amount of available work. That preserves the old elastic behaviour: one task
// starts one worker, not the whole pool.
func (s *taskSched) ensureWorkersLocked() {
	work := int64(len(s.queue) - s.head)
	for _, d := range s.deques {
		if b, t := d.bottom.Load(), d.top.Load(); b > t {
			work += b - t
			if work >= s.target {
				break
			}
		}
	}
	for work > 0 && int64(s.workers) < s.target {
		s.startWorkerLocked()
		work--
	}
}

// steal checks other workers' deques at a pseudorandom starting offset.
func (s *taskSched) steal(w *taskWorker) *taskNode {
	snap := s.dequeSnap.Load()
	if snap == nil || len(snap.deques) == 0 {
		return nil
	}
	n := len(snap.deques)
	var start int
	if w != nil {
		start = w.nextRand(n)
	} else {
		start = int(s.stealSeq.Add(0x9e3779b97f4a7c15) % uint64(n))
	}
	for i := 0; i < n; i++ {
		idx := start + i
		if idx >= n {
			idx -= n
		}
		d := snap.deques[idx]
		if w != nil && d == w.deque {
			continue
		}
		if task := d.stealTop(); task != nil {
			return task
		}
	}
	return nil
}

// park sleeps until work appears or the worker should retire. It reports false
// when the worker must exit because the pool target has shrunk.
func (s *taskSched) park() bool {
	s.mu.Lock()
	for {
		if int64(s.workers) > s.target {
			s.workers--
			s.mu.Unlock()
			return false
		}
		s.idle.Add(1)
		if s.hasAnyWorkLocked() {
			s.idle.Add(-1)
			s.mu.Unlock()
			return true
		}
		s.cond.Wait()
		s.idle.Add(-1)
	}
}

// drainAndRetire moves any remaining own-deque tasks to the injection queue and
// returns the slot for reuse. Draining prevents work from being stranded on a
// deque whose owner has exited.
func (s *taskSched) drainAndRetire(w *taskWorker) {
	var drained []*taskNode
	for {
		n := w.deque.popBottom()
		if n == nil {
			break
		}
		drained = append(drained, n)
	}

	s.mu.Lock()
	if len(drained) > 0 {
		s.queue = append(s.queue, drained...)
		s.ensureWorkersLocked()
		s.cond.Broadcast()
	}
	s.freeSlots = append(s.freeSlots, w.id)
	s.mu.Unlock()
}

func (s *taskSched) worker(w *taskWorker) {
	ticks := 0
	for {
		// Periodically favour the global queue for fairness, mirroring the
		// Go scheduler's every-61st-task global check.
		if ticks%61 == 0 {
			if n := s.popInject(); n != nil {
				n.run(w)
				ticks++
				continue
			}
		}
		if n := w.deque.popBottom(); n != nil {
			n.run(w)
			ticks++
			continue
		}
		if n := s.popInject(); n != nil {
			n.run(w)
			ticks++
			continue
		}
		if n := s.steal(w); n != nil {
			n.run(w)
			ticks++
			continue
		}
		if !s.park() {
			s.drainAndRetire(w)
			return
		}
	}
}

// taskNode is one unit of asynchronous work plus its dependency bookkeeping.
type taskNode struct {
	scope *TaskScope
	child *TaskScope
	fn    func(*TaskScope)

	pendingDeps atomic.Int32
	finished    atomic.Bool
	enqueued    atomic.Bool
	started     atomic.Bool

	// successors is guarded by scope.depMu.
	successors []*taskNode

	depAddrs  []uintptr
	keepAlive []any
}

func (n *taskNode) enqueueNode() {
	if !n.enqueued.CompareAndSwap(false, true) {
		return
	}
	// A task spawned from a worker-owned scope belongs on that worker's deque.
	// External callers and the shared team root scope use the injection queue.
	if n.scope != nil {
		if w := n.scope.worker.Load(); w != nil {
			w.deque.pushBottom(n)
			taskScheduler.notify()
			return
		}
	}
	taskScheduler.enqueue(n)
}

func (n *taskNode) run(w *taskWorker) {
	if !n.started.CompareAndSwap(false, true) {
		return
	}
	// The child scope is owned by the goroutine running this node, so it can
	// safely remember the worker for any tasks the body spawns.
	n.child.worker.Store(w)
	defer func() {
		if r := recover(); r != nil {
			n.scope.capturePanic(r)
		}
		n.finish()
	}()
	n.fn(n.child)
}

func (n *taskNode) finish() {
	n.scope.finishDeps(n)
	n.scope.direct.Add(-1)
	n.scope.addOutstanding(-1)
	taskScheduler.notify()
}

// Taskgroup is the top-level convenience form. It creates an independent root
// scope, runs body under a child group, and waits for the entire subtree while
// helping execute ready tasks.
func Taskgroup(body func(ts *TaskScope)) {
	root := NewTaskScope()
	root.Taskgroup(body)
}

// TaskScope is an explicit task tree node. Every goroutine owns the scope it
// is currently executing in, so nesting the same goroutine never has to
// overwrite a goroutine-id map - the scopes are plain values passed in and out.
type TaskScope struct {
	parent *TaskScope
	team   *Team

	// worker is the scheduler worker currently executing this scope's body, or
	// nil for external roots and the shared team root scope. It is atomic
	// because a dependency release may consult it from another goroutine.
	worker atomic.Pointer[taskWorker]

	mu       sync.Mutex
	children []*taskNode

	direct      atomic.Int64
	outstanding atomic.Int64

	depMu sync.Mutex
	deps  map[uintptr]*depEntry

	panicMu    sync.Mutex
	firstPanic any
	hasPanic   bool
}

// NewTaskScope creates an independent root task scope for use outside a
// Parallel region.
func NewTaskScope() *TaskScope {
	return &TaskScope{}
}

func newChildScope(parent *TaskScope) *TaskScope {
	s := &TaskScope{parent: parent}
	if parent != nil {
		s.team = parent.team
		if w := parent.worker.Load(); w != nil {
			s.worker.Store(w)
		}
	}
	return s
}

// addOutstanding increments (or decrements) the subtree task count up the
// ancestor chain. A taskgroup can therefore wait for every descendant, not
// just its direct children.
func (s *TaskScope) addOutstanding(delta int64) {
	for p := s; p != nil; p = p.parent {
		p.outstanding.Add(delta)
	}
}

func (s *TaskScope) capturePanic(v any) {
	if s == nil {
		return
	}
	root := s
	for root.parent != nil {
		root = root.parent
	}
	if root.team != nil {
		root.team.capturePanic(v)
		return
	}
	root.panicMu.Lock()
	if !root.hasPanic {
		root.firstPanic = v
		root.hasPanic = true
	}
	root.panicMu.Unlock()
}

func (s *TaskScope) rootPanic() (any, bool) {
	if s == nil {
		return nil, false
	}
	root := s
	for root.parent != nil {
		root = root.parent
	}
	root.panicMu.Lock()
	defer root.panicMu.Unlock()
	return root.firstPanic, root.hasPanic
}

// waitSubtree blocks until outstanding reaches zero, actively executing ready
// tasks while it waits. Checking the counter while holding the scheduler lock
// closes the lost-wakeup window between the check and the cond.Wait.
func (s *TaskScope) waitSubtree() {
	if s == nil {
		return
	}
	w := s.worker.Load()
	for {
		if s.outstanding.Load() == 0 {
			return
		}
		if taskScheduler.tryRunOne(w) {
			continue
		}
		taskScheduler.mu.Lock()
		taskScheduler.idle.Add(1)
		if s.outstanding.Load() == 0 || taskScheduler.hasAnyWorkLocked() {
			taskScheduler.idle.Add(-1)
			taskScheduler.mu.Unlock()
			continue
		}
		taskScheduler.cond.Wait()
		taskScheduler.idle.Add(-1)
		taskScheduler.mu.Unlock()
	}
}

func (s *TaskScope) pruneChildren() {
	s.mu.Lock()
	if len(s.children) > 0 {
		live := s.children[:0]
		for _, c := range s.children {
			if !c.finished.Load() {
				live = append(live, c)
			}
		}
		for i := len(live); i < len(s.children); i++ {
			s.children[i] = nil
		}
		s.children = live
	}
	s.mu.Unlock()
}

// Task spawns body as an asynchronous child task.
func (s *TaskScope) Task(body func(ts *TaskScope)) {
	defer startTraceRegion("gompher:task").end()
	if s == nil {
		runSynchronously(nil, body)
		return
	}
	s.spawn(body, nil)
}

// TaskIf conditionally spawns a task. When cond is false it runs body
// synchronously in a fresh child scope and drains that scope before returning.
func (s *TaskScope) TaskIf(cond bool, body func(ts *TaskScope)) {
	if !cond {
		runSynchronously(s, body)
		return
	}
	s.Task(body)
}

// TaskWithDepend spawns body as a task ordered by its data-flow dependencies.
func (s *TaskScope) TaskWithDepend(deps []Dep, body func(ts *TaskScope)) {
	if s == nil {
		runSynchronously(nil, body)
		return
	}
	s.spawn(body, dedupeDeps(deps))
}

// TaskWithDependIf conditionally spawns a dependency-ordered task.
func (s *TaskScope) TaskWithDependIf(cond bool, deps []Dep, body func(ts *TaskScope)) {
	if !cond {
		runSynchronously(s, body)
		return
	}
	s.TaskWithDepend(deps, body)
}

func (s *TaskScope) spawn(body func(*TaskScope), deps []Dep) {
	n := &taskNode{
		scope: s,
		child: newChildScope(s),
		fn:    body,
	}

	s.mu.Lock()
	s.children = append(s.children, n)
	s.mu.Unlock()
	s.direct.Add(1)
	s.addOutstanding(1)

	if len(deps) == 0 {
		n.enqueueNode()
		return
	}
	s.registerDeps(n, deps)
}

func runSynchronously(s *TaskScope, body func(*TaskScope)) {
	child := newChildScope(s)
	func() {
		defer func() {
			if r := recover(); r != nil {
				child.capturePanic(r)
			}
		}()
		body(child)
	}()
	child.waitSubtree()
	if p, ok := child.rootPanic(); ok {
		panic(p)
	}
}

// Taskwait waits for direct children only. Completed children are pruned from
// the scope so long Task+Taskwait loops do not accumulate memory.
func (s *TaskScope) Taskwait() {
	defer startTraceRegion("gompher:taskwait").end()
	if s == nil {
		return
	}
	w := s.worker.Load()
	for {
		s.pruneChildren()
		if s.direct.Load() == 0 {
			return
		}
		if taskScheduler.tryRunOne(w) {
			continue
		}
		taskScheduler.mu.Lock()
		taskScheduler.idle.Add(1)
		if s.direct.Load() == 0 || taskScheduler.hasAnyWorkLocked() {
			taskScheduler.idle.Add(-1)
			taskScheduler.mu.Unlock()
			continue
		}
		taskScheduler.cond.Wait()
		taskScheduler.idle.Add(-1)
		taskScheduler.mu.Unlock()
	}
}

// Taskgroup runs body in a child scope and waits for the entire child subtree,
// including tasks spawned by tasks at any depth. The first panic is re-raised
// after all outstanding work has been drained.
func (s *TaskScope) Taskgroup(body func(ts *TaskScope)) {
	defer startTraceRegion("gompher:taskgroup").end()
	if s == nil {
		root := NewTaskScope()
		root.Taskgroup(body)
		return
	}

	g := newChildScope(s)
	func() {
		defer func() {
			if r := recover(); r != nil {
				g.capturePanic(r)
			}
		}()
		body(g)
	}()

	g.waitSubtree()
	if p, ok := g.rootPanic(); ok {
		panic(p)
	}
}

// Taskloop partitions [0, iterations) into grainsize chunks and executes them
// as tasks. Unless nogroup is true the chunks are wrapped in an implicit
// taskgroup, so all of them complete before Taskloop returns.
func (s *TaskScope) Taskloop(iterations, grainsize int, nogroup bool, body func(start, end int)) {
	defer startTraceRegion("gompher:taskloop").end()
	if iterations <= 0 {
		return
	}
	if grainsize <= 0 {
		grainsize = 1
	}

	run := func(scope *TaskScope) {
		for start := 0; start < iterations; {
			end := iterations
			if grainsize < iterations-start {
				end = start + grainsize
			}
			lo, hi := start, end
			scope.Task(func(ts *TaskScope) {
				body(lo, hi)
			})
			start = end
		}
	}

	if nogroup {
		if s == nil {
			root := NewTaskScope()
			run(root)
			root.waitSubtree()
			if p, ok := root.rootPanic(); ok {
				panic(p)
			}
			return
		}
		run(s)
		return
	}

	s.Taskgroup(func(g *TaskScope) {
		run(g)
	})
}
