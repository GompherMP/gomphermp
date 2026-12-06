package runtime

import (
	"sync"
)

// teamBarrier is a reusable, generation-based barrier. Waiters observe the
// generation counter on entry and only proceed once it has advanced, which
// avoids lost wakeups and spurious-wakeup loops. A panic anywhere in the team
// poisons the barrier: every current and future wait returns immediately, so a
// failed thread can never leave its peers blocked forever.
type teamBarrier struct {
	mu        sync.Mutex
	cond      *sync.Cond
	size      int
	count     int
	gen       uint64
	poisoned  bool
	onRelease func()

	_ [cacheLineSize]byte
}

func newTeamBarrier(size int, onRelease func()) *teamBarrier {
	b := &teamBarrier{size: size, onRelease: onRelease}
	b.cond = sync.NewCond(&b.mu)
	return b
}

// poison releases every current waiter and makes every future wait a no-op.
func (b *teamBarrier) poison() {
	b.mu.Lock()
	if !b.poisoned {
		b.poisoned = true
		b.cond.Broadcast()
	}
	b.mu.Unlock()
}

func (b *teamBarrier) wait() {
	if b.size <= 0 {
		return
	}

	b.mu.Lock()
	if b.poisoned {
		b.mu.Unlock()
		return
	}

	if b.size == 1 {
		// A one-thread team still recycles construct state at each implicit
		// barrier, but needs no rendezvous.
		if b.onRelease != nil {
			b.onRelease()
		}
		b.mu.Unlock()
		return
	}

	gen := b.gen
	b.count++
	if b.count == b.size {
		if b.onRelease != nil {
			b.onRelease()
		}
		b.count = 0
		b.gen++
		b.cond.Broadcast()
		b.mu.Unlock()
		return
	}

	for gen == b.gen && !b.poisoned {
		b.cond.Wait()
	}
	b.mu.Unlock()
}

// Barrier is the top-level convenience form. With the explicit-context API a
// top-level call has no team to synchronize, so it is a no-op. Threads inside a
// region use (*Thread).Barrier instead.
func Barrier() {}

var (
	anonCritical  sync.Mutex
	namedCritical sync.Map // map[string]*sync.Mutex
)

// Critical provides mutual exclusion around body. An empty name uses a private
// anonymous mutex; a non-empty name maps to a per-name mutex cached in a
// sync.Map, so unrelated names never contend on runtime-internal locking.
func Critical(name string, body func()) {
	if name == "" {
		anonCritical.Lock()
		defer anonCritical.Unlock()
		body()
		return
	}

	actual, _ := namedCritical.LoadOrStore(name, &sync.Mutex{})
	mu := actual.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	body()
}
