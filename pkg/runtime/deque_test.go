package runtime

import (
	goruntime "runtime"
	"sync"
	"sync/atomic"
	"testing"
)

func TestWorkDeque_EmptyPopsAndSteals(t *testing.T) {
	d := newWorkDeque()
	if got := d.popBottom(); got != nil {
		t.Fatalf("popBottom on empty deque = %v, want nil", got)
	}
	if got := d.stealTop(); got != nil {
		t.Fatalf("stealTop on empty deque = %v, want nil", got)
	}
}

func TestWorkDeque_LIFOAndFIFO(t *testing.T) {
	d := newWorkDeque()
	nodes := []*taskNode{{}, {}, {}}
	for _, n := range nodes {
		d.pushBottom(n)
	}

	// Thieves take the oldest item (FIFO).
	if got := d.stealTop(); got != nodes[0] {
		t.Fatalf("first steal = %p, want %p", got, nodes[0])
	}
	if got := d.stealTop(); got != nodes[1] {
		t.Fatalf("second steal = %p, want %p", got, nodes[1])
	}

	// The owner takes the newest item (LIFO).
	if got := d.popBottom(); got != nodes[2] {
		t.Fatalf("popBottom = %p, want %p", got, nodes[2])
	}
	if got := d.popBottom(); got != nil {
		t.Fatalf("popBottom after drain = %p, want nil", got)
	}
}

func TestWorkDeque_GrowsPastInitialCapacity(t *testing.T) {
	const n = 10000
	d := newWorkDeque()
	nodes := make([]*taskNode, n)
	for i := range nodes {
		nodes[i] = &taskNode{}
		d.pushBottom(nodes[i])
	}
	if cap := d.buf.Load().size; cap <= initialDequeCap {
		t.Fatalf("deque capacity = %d after %d pushes, want > %d", cap, n, initialDequeCap)
	}
	// LIFO drain must return every node in reverse push order with no drops.
	for i := n - 1; i >= 0; i-- {
		if got := d.popBottom(); got != nodes[i] {
			t.Fatalf("popBottom at %d = %p, want %p", i, got, nodes[i])
		}
	}
	if got := d.popBottom(); got != nil {
		t.Fatalf("popBottom after full drain = %p, want nil", got)
	}
}

func TestWorkDeque_StealAfterGrowth(t *testing.T) {
	const n = 4096
	d := newWorkDeque()
	nodes := make([]*taskNode, n)
	for i := range nodes {
		nodes[i] = &taskNode{}
		d.pushBottom(nodes[i])
	}
	for i := 0; i < n; i++ {
		if got := d.stealTop(); got != nodes[i] {
			t.Fatalf("steal %d = %p, want %p", i, got, nodes[i])
		}
	}
	if got := d.stealTop(); got != nil {
		t.Fatalf("steal after drain = %p, want nil", got)
	}
}

// TestWorkDeque_ConcurrentStealExactOnce is the race-detector stress test. One
// owner pushes and pops 50,000 tasks while eight thieves steal from the FIFO
// end. Every task must be returned exactly once: no duplicates, no drops.
func TestWorkDeque_ConcurrentStealExactOnce(t *testing.T) {
	const total = 50000
	const thieves = 8

	d := newWorkDeque()
	nodes := make([]*taskNode, total)
	for i := range nodes {
		nodes[i] = &taskNode{}
	}

	var done atomic.Bool
	var wg sync.WaitGroup
	start := make(chan struct{})
	ready := make(chan struct{}, thieves)
	stolen := make([][]*taskNode, thieves)

	for i := 0; i < thieves; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			ready <- struct{}{}
			<-start
			local := stolen[i]
			for {
				if n := d.stealTop(); n != nil {
					local = append(local, n)
					continue
				}
				if done.Load() {
					// One final attempt closes the window with the owner's
					// last pop before it published done.
					if n := d.stealTop(); n != nil {
						local = append(local, n)
						continue
					}
					stolen[i] = local
					return
				}
				goruntime.Gosched()
			}
		}()
	}

	for i := 0; i < thieves; i++ {
		<-ready
	}

	owner := make([]*taskNode, 0, total)
	close(start)
	for _, n := range nodes {
		d.pushBottom(n)
	}
	for {
		n := d.popBottom()
		if n == nil {
			break
		}
		owner = append(owner, n)
	}
	done.Store(true)
	wg.Wait()

	seen := make(map[*taskNode]int, total)
	for _, n := range owner {
		seen[n]++
	}
	for _, local := range stolen {
		for _, n := range local {
			seen[n]++
		}
	}

	if len(seen) != total {
		t.Fatalf("observed %d distinct tasks, want %d", len(seen), total)
	}
	for n := range nodes {
		if got := seen[nodes[n]]; got != 1 {
			t.Fatalf("task %d observed %d times, want exactly 1", n, got)
		}
	}
}
