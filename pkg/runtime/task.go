package runtime

import (
	goruntime "runtime"
	"sync"
	"sync/atomic"
)

// taskScheduler owns the shared ready-task queue. It is deliberately separate
// from the parallel-region worker pool: tasks must be able to make progress
// while every region thread is parked at a barrier or waiting for children.
//
// There are at most PoolSize() scheduler workers. Waiting goroutines help by
// popping ready tasks themselves, so a recursive task tree of arbitrary depth
// makes progress with a bounded number of goroutines.
type taskSched struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []*taskNode
	head    int
	workers int
	target  int64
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
	for s.workers < int(s.target) && s.workers < len(s.queue)-s.head {
		s.workers++
		go s.worker()
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *taskSched) enqueue(n *taskNode) {
	s.mu.Lock()
	s.queue = append(s.queue, n)
	for s.workers < int(s.target) && s.workers < len(s.queue)-s.head {
		s.workers++
		go s.worker()
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *taskSched) hasWorkLocked() bool {
	return s.head < len(s.queue)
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

// tryRunOne pops and runs one ready task. It reports whether any work was
// available. Helpers call exactly this when they would otherwise block.
func (s *taskSched) tryRunOne() bool {
	s.mu.Lock()
	if !s.hasWorkLocked() {
		s.mu.Unlock()
		return false
	}
	n := s.popLocked()
	s.mu.Unlock()
	n.run()
	return true
}

func (s *taskSched) notify() {
	s.mu.Lock()
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *taskSched) worker() {
	for {
		s.mu.Lock()
		for !s.hasWorkLocked() {
			if int64(s.workers) > s.target {
				s.workers--
				s.mu.Unlock()
				return
			}
			s.cond.Wait()
		}
		if int64(s.workers) > s.target {
			s.workers--
			s.mu.Unlock()
			return
		}
		n := s.popLocked()
		s.mu.Unlock()
		n.run()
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
	if n.enqueued.CompareAndSwap(false, true) {
		taskScheduler.enqueue(n)
	}
}

func (n *taskNode) run() {
	if !n.started.CompareAndSwap(false, true) {
		return
	}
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
	for {
		if s.outstanding.Load() == 0 {
			return
		}
		if taskScheduler.tryRunOne() {
			continue
		}
		taskScheduler.mu.Lock()
		if s.outstanding.Load() == 0 || taskScheduler.hasWorkLocked() {
			taskScheduler.mu.Unlock()
			continue
		}
		taskScheduler.cond.Wait()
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
	if s == nil {
		return
	}
	for {
		s.pruneChildren()
		if s.direct.Load() == 0 {
			return
		}
		if taskScheduler.tryRunOne() {
			continue
		}
		taskScheduler.mu.Lock()
		if s.direct.Load() == 0 || taskScheduler.hasWorkLocked() {
			taskScheduler.mu.Unlock()
			continue
		}
		taskScheduler.cond.Wait()
		taskScheduler.mu.Unlock()
	}
}

// Taskgroup runs body in a child scope and waits for the entire child subtree,
// including tasks spawned by tasks at any depth. The first panic is re-raised
// after all outstanding work has been drained.
func (s *TaskScope) Taskgroup(body func(ts *TaskScope)) {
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
