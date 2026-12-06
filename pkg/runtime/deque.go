package runtime

import "sync/atomic"

// initialDequeCap is the initial power-of-two capacity of a work deque. It is
// deliberately small so short-lived recursive task trees never pay for a large
// allocation; pushBottom grows it by a factor of two as needed.
const initialDequeCap int64 = 256

// ringBuf is a power-of-two circular buffer of atomically published task slots.
// Every slot is an atomic.Pointer so the race detector sees the happens-before
// edge between the owner publishing a task and a thief reading it.
type ringBuf struct {
	size  int64
	mask  int64
	slots []atomic.Pointer[taskNode]
}

func newRingBuf(size int64) *ringBuf {
	if size < 1 {
		size = 1
	}
	// Round up to the next power of two. Callers pass powers of two already,
	// but doing it here keeps the indexing invariant unconditional.
	if size&(size-1) != 0 {
		p := int64(1)
		for p < size {
			p <<= 1
		}
		size = p
	}
	return &ringBuf{
		size:  size,
		mask:  size - 1,
		slots: make([]atomic.Pointer[taskNode], size),
	}
}

// at returns the atomic slot for the monotonically increasing deque index i.
func (r *ringBuf) at(i int64) *atomic.Pointer[taskNode] {
	return &r.slots[i&r.mask]
}

// workDeque is a Chase-Lev work-stealing deque of *taskNode.
//
// The owner goroutine is the only one allowed to call pushBottom and popBottom.
// Any number of thieves may concurrently call stealTop. top and bottom are
// monotonically increasing int64 counters; slots are addressed modulo the ring
// capacity. Growth happens only on the owner path and publishes a new buffer
// with atomic.Pointer, so a thief that captured the old buffer still reads the
// same task pointers for the live [top, bottom) range.
type workDeque struct {
	top    atomic.Int64
	bottom atomic.Int64
	buf    atomic.Pointer[ringBuf]
}

func newWorkDeque() *workDeque {
	d := &workDeque{}
	d.buf.Store(newRingBuf(initialDequeCap))
	return d
}

// pushBottom appends t at the owner's (LIFO) end. Called by exactly one owner
// goroutine at a time.
func (d *workDeque) pushBottom(t *taskNode) {
	b := d.bottom.Load()
	top := d.top.Load()
	buf := d.buf.Load()

	// Grow before publishing the new item so [top, b) always fits in the new
	// buffer and the new item can be stored at its final index. Grow only when
	// the live range has reached capacity.
	if b-top >= buf.size {
		nb := d.grow(buf, top, b)
		d.buf.Store(nb)
		buf = nb
	}

	buf.at(b).Store(t)
	d.bottom.Store(b + 1)
}

// popBottom removes and returns the owner's most recently pushed task. Called
// by exactly one owner goroutine at a time.
func (d *workDeque) popBottom() *taskNode {
	b := d.bottom.Load() - 1
	d.bottom.Store(b)
	top := d.top.Load()

	if top > b {
		// The deque is empty. Restore bottom to top so future pushes use the
		// same index the next free slot expects.
		d.bottom.Store(top)
		return nil
	}

	buf := d.buf.Load()
	val := buf.at(b).Load()

	if top < b {
		// There is more than one item, so a concurrent thief necessarily works
		// on a lower index (top) and can never read this slot. Clearing it is
		// safe and lets the task be collected.
		buf.at(b).Store(nil)
		return val
	}

	// top == b: exactly one item remains, so the owner races thieves for it.
	// A thief that loses the CAS discards whatever it read; a thief that wins
	// already loaded the non-nil value before its CAS. Only the winner may
	// return the task, and the owner clears the slot only after winning.
	if d.top.CompareAndSwap(top, top+1) {
		buf.at(b).Store(nil)
		d.bottom.Store(top + 1)
		return val
	}
	d.bottom.Store(top + 1)
	return nil
}

// stealTop removes and returns the thief's (FIFO) oldest task, or nil when the
// deque is empty or another thief won the race. May be called concurrently by
// any number of goroutines.
func (d *workDeque) stealTop() *taskNode {
	top := d.top.Load()
	bottom := d.bottom.Load()
	if top >= bottom {
		return nil
	}

	// Capture buf after the index snapshot. If the owner grows concurrently,
	// both the old and the new buffer hold the same pointer for every live
	// index, so either choice is correct. A value stolen by us is never cleared
	// by the owner at this index; only the CAS winner returns it.
	buf := d.buf.Load()
	val := buf.at(top).Load()
	if d.top.CompareAndSwap(top, top+1) {
		return val
	}
	return nil
}

// grow copies the live [top, bottom) range into a buffer twice as large. Called
// only by the owner.
func (d *workDeque) grow(old *ringBuf, top, bottom int64) *ringBuf {
	nb := newRingBuf(old.size * 2)
	for i := top; i < bottom; i++ {
		nb.at(i).Store(old.at(i).Load())
	}
	return nb
}

// empty reports whether the deque currently appears empty. It is only a hint:
// concurrent pushes/steals may change the answer immediately afterwards.
func (d *workDeque) empty() bool {
	return d.top.Load() >= d.bottom.Load()
}
