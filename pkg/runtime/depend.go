package runtime

import "unsafe"

// DepKind is the access mode of a dependency token.
type DepKind uint8

const (
	// DepIn is a read dependency.
	DepIn DepKind = iota
	// DepOut is a write dependency.
	DepOut
	// DepInOut is a read-modify-write dependency.
	DepInOut
)

// Dep describes one data-flow dependency. Only the address of the variable is
// used as a correlation key; the runtime never dereferences it. keepAlive holds
// a reference to the original pointer so the token cannot be collected while
// the task is pending.
type Dep struct {
	addr      uintptr
	keepAlive any
	kind      DepKind
}

// In declares a read dependency on *p.
func In[T any](p *T) Dep {
	return Dep{addr: uintptr(unsafe.Pointer(p)), keepAlive: p, kind: DepIn}
}

// Out declares a write dependency on *p.
func Out[T any](p *T) Dep {
	return Dep{addr: uintptr(unsafe.Pointer(p)), keepAlive: p, kind: DepOut}
}

// InOut declares a read-modify-write dependency on *p.
func InOut[T any](p *T) Dep {
	return Dep{addr: uintptr(unsafe.Pointer(p)), keepAlive: p, kind: DepInOut}
}

// depEntry tracks the unfinished predecessor tasks for one address. All access
// is guarded by the owning TaskScope's depMu.
type depEntry struct {
	writer  *taskNode
	readers []*taskNode
}

func (e *depEntry) prune() {
	if e.writer != nil && e.writer.finished.Load() {
		e.writer = nil
	}
	if len(e.readers) > 0 {
		live := e.readers[:0]
		for _, r := range e.readers {
			if !r.finished.Load() {
				live = append(live, r)
			}
		}
		for i := len(live); i < len(e.readers); i++ {
			e.readers[i] = nil
		}
		e.readers = live
	}
}

func (e *depEntry) empty() bool {
	return e.writer == nil && len(e.readers) == 0
}

func mergeDepKind(a, b DepKind) DepKind {
	read := a == DepIn || a == DepInOut || b == DepIn || b == DepInOut
	write := a == DepOut || a == DepInOut || b == DepOut || b == DepInOut
	switch {
	case read && write:
		return DepInOut
	case write:
		return DepOut
	default:
		return DepIn
	}
}

// dedupeDeps collapses repeated addresses and merges their access modes. This
// is what makes the same address appearing twice in one task harmless: without
// it, a task could register itself as its own predecessor and deadlock.
func dedupeDeps(deps []Dep) []Dep {
	if len(deps) == 0 {
		return nil
	}
	if len(deps) == 1 {
		return deps
	}

	out := make([]Dep, 0, len(deps))
	index := make(map[uintptr]int, len(deps))
	for _, d := range deps {
		if j, ok := index[d.addr]; ok {
			out[j].kind = mergeDepKind(out[j].kind, d.kind)
			if out[j].keepAlive == nil {
				out[j].keepAlive = d.keepAlive
			}
			continue
		}
		index[d.addr] = len(out)
		out = append(out, d)
	}
	return out
}

func addSuccessor(pred, succ *taskNode) {
	// Called with scope.depMu held.
	succ.pendingDeps.Add(1)
	pred.successors = append(pred.successors, succ)
}

// registerDeps wires n into the scope's dependency table. It never blocks a
// goroutine: a task either becomes ready immediately or is recorded as a
// successor of its unfinished predecessors.
func (s *TaskScope) registerDeps(n *taskNode, deps []Dep) {
	s.depMu.Lock()
	if s.deps == nil {
		s.deps = make(map[uintptr]*depEntry, len(deps))
	}

	for _, d := range deps {
		e := s.deps[d.addr]
		if e == nil {
			e = &depEntry{}
			s.deps[d.addr] = e
		}
		e.prune()

		read := d.kind == DepIn || d.kind == DepInOut
		write := d.kind == DepOut || d.kind == DepInOut

		if read && !write {
			if e.writer != nil {
				addSuccessor(e.writer, n)
			}
			e.readers = append(e.readers, n)
		}
		if write {
			if e.writer != nil {
				addSuccessor(e.writer, n)
			}
			for _, r := range e.readers {
				addSuccessor(r, n)
			}
			e.writer = n
			e.readers = nil
		}

		n.depAddrs = append(n.depAddrs, d.addr)
		if d.keepAlive != nil {
			n.keepAlive = append(n.keepAlive, d.keepAlive)
		}
	}
	// n is ready if it has no unfinished predecessors. The check happens while
	// depMu is still held, so a predecessor cannot finish between the count and
	// the enqueue and enqueue n a second time.
	if n.pendingDeps.Load() == 0 {
		n.enqueueNode()
	}
	s.depMu.Unlock()
}

// finishDeps marks n finished, releases each successor, and prunes n from the
// scope's dependency table. It runs on every exit path, including panics.
func (s *TaskScope) finishDeps(n *taskNode) {
	s.depMu.Lock()
	n.finished.Store(true)

	var ready []*taskNode
	for _, succ := range n.successors {
		if succ.pendingDeps.Add(-1) == 0 {
			ready = append(ready, succ)
		}
	}
	n.successors = nil

	for _, addr := range n.depAddrs {
		if e := s.deps[addr]; e != nil {
			e.prune()
			if e.empty() {
				delete(s.deps, addr)
			}
		}
	}
	n.depAddrs = nil
	n.keepAlive = nil
	s.depMu.Unlock()

	for _, succ := range ready {
		succ.enqueueNode()
	}
}
