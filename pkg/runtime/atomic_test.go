package runtime

import (
	"math"
	"sync"
	"testing"
)

func TestAtomicIntOps(t *testing.T) {
	var v int
	if got := AtomicAddInt(&v, 5); got != 5 {
		t.Fatalf("AddInt = %d, want 5", got)
	}
	if got := AtomicSubInt(&v, 2); got != 3 {
		t.Fatalf("SubInt = %d, want 3", got)
	}
	AtomicStoreInt(&v, 0b1010)
	if got := AtomicAndInt(&v, 0b1100); got != 0b1000 {
		t.Fatalf("AndInt = %d, want 8", got)
	}
	if got := AtomicOrInt(&v, 0b0011); got != 0b1011 {
		t.Fatalf("OrInt = %d, want 11", got)
	}
	if got := AtomicXorInt(&v, 0b1111); got != 0b0100 {
		t.Fatalf("XorInt = %d, want 4", got)
	}
	AtomicStoreInt(&v, 3)
	if got := AtomicMulInt(&v, 7); got != 21 {
		t.Fatalf("MulInt = %d, want 21", got)
	}
	if got := AtomicDivInt(&v, 3); got != 7 {
		t.Fatalf("DivInt = %d, want 7", got)
	}
	AtomicStoreInt(&v, math.MaxInt)
	if got := AtomicLoadInt(&v); got != math.MaxInt {
		t.Fatalf("LoadInt = %d, want %d", got, math.MaxInt)
	}
	if got := AtomicAddInt(&v, -1); got != math.MaxInt-1 {
		t.Fatalf("AddInt at MaxInt = %d, want %d", got, math.MaxInt-1)
	}
}

func TestAtomicInt32Ops(t *testing.T) {
	var v int32
	AtomicStoreInt32(&v, math.MaxInt32)
	if got := AtomicLoadInt32(&v); got != math.MaxInt32 {
		t.Fatalf("LoadInt32 = %d", got)
	}
	AtomicAddInt32(&v, -1)
	AtomicStoreInt32(&v, 0b1010)
	if got := AtomicAndInt32(&v, 0b1100); got != 0b1000 {
		t.Fatalf("AndInt32 = %d", got)
	}
	if got := AtomicOrInt32(&v, 1); got != 0b1001 {
		t.Fatalf("OrInt32 = %d", got)
	}
	if got := AtomicXorInt32(&v, 0b1111); got != 0b0110 {
		t.Fatalf("XorInt32 = %d", got)
	}
	AtomicStoreInt32(&v, 6)
	if got := AtomicMulInt32(&v, 7); got != 42 {
		t.Fatalf("MulInt32 = %d", got)
	}
	if got := AtomicDivInt32(&v, 6); got != 7 {
		t.Fatalf("DivInt32 = %d", got)
	}
	if got := AtomicSubInt32(&v, 8); got != -1 {
		t.Fatalf("SubInt32 = %d", got)
	}
}

func TestAtomicInt64Ops(t *testing.T) {
	var v int64
	AtomicStoreInt64(&v, math.MaxInt64)
	if got := AtomicLoadInt64(&v); got != math.MaxInt64 {
		t.Fatalf("LoadInt64 = %d", got)
	}
	AtomicStoreInt64(&v, math.MinInt64)
	if got := AtomicLoadInt64(&v); got != math.MinInt64 {
		t.Fatalf("LoadInt64 MinInt64 = %d", got)
	}
	AtomicStoreInt64(&v, -3)
	AtomicAddInt64(&v, 1)
	if got := AtomicSubInt64(&v, 0); got != -2 {
		t.Fatalf("SubInt64 = %d", got)
	}
	AtomicStoreInt64(&v, 0b1010)
	if got := AtomicAndInt64(&v, 0b1100); got != 0b1000 {
		t.Fatalf("AndInt64 = %d", got)
	}
	if got := AtomicOrInt64(&v, 1); got != 0b1001 {
		t.Fatalf("OrInt64 = %d", got)
	}
	if got := AtomicXorInt64(&v, 0b1111); got != 0b0110 {
		t.Fatalf("XorInt64 = %d", got)
	}
	AtomicStoreInt64(&v, 100)
	if got := AtomicMulInt64(&v, 3); got != 300 {
		t.Fatalf("MulInt64 = %d", got)
	}
	if got := AtomicDivInt64(&v, 5); got != 60 {
		t.Fatalf("DivInt64 = %d", got)
	}
}

func TestAtomicUintOps(t *testing.T) {
	var v uint
	AtomicStoreUint(&v, math.MaxUint)
	if got := AtomicLoadUint(&v); got != math.MaxUint {
		t.Fatalf("LoadUint = %d", got)
	}
	AtomicSubUint(&v, 1)
	AtomicStoreUint(&v, 0b1010)
	if got := AtomicAndUint(&v, 0b1100); got != 0b1000 {
		t.Fatalf("AndUint = %d", got)
	}
	if got := AtomicOrUint(&v, 1); got != 0b1001 {
		t.Fatalf("OrUint = %d", got)
	}
	if got := AtomicXorUint(&v, 0b1111); got != 0b0110 {
		t.Fatalf("XorUint = %d", got)
	}
	AtomicStoreUint(&v, 9)
	if got := AtomicMulUint(&v, 3); got != 27 {
		t.Fatalf("MulUint = %d", got)
	}
	if got := AtomicDivUint(&v, 3); got != 9 {
		t.Fatalf("DivUint = %d", got)
	}
	if got := AtomicAddUint(&v, 1); got != 10 {
		t.Fatalf("AddUint = %d", got)
	}
}

func TestAtomicUint32Ops(t *testing.T) {
	var v uint32
	AtomicStoreUint32(&v, math.MaxUint32)
	if got := AtomicLoadUint32(&v); got != math.MaxUint32 {
		t.Fatalf("LoadUint32 = %d", got)
	}
	AtomicStoreUint32(&v, 0b1010)
	if got := AtomicAndUint32(&v, 0b1100); got != 0b1000 {
		t.Fatalf("AndUint32 = %d", got)
	}
	if got := AtomicOrUint32(&v, 1); got != 0b1001 {
		t.Fatalf("OrUint32 = %d", got)
	}
	if got := AtomicXorUint32(&v, 0b1111); got != 0b0110 {
		t.Fatalf("XorUint32 = %d", got)
	}
	AtomicStoreUint32(&v, 8)
	if got := AtomicMulUint32(&v, 4); got != 32 {
		t.Fatalf("MulUint32 = %d", got)
	}
	if got := AtomicDivUint32(&v, 8); got != 4 {
		t.Fatalf("DivUint32 = %d", got)
	}
	if got := AtomicSubUint32(&v, 5); got != math.MaxUint32 {
		t.Fatalf("SubUint32 wrap = %d", got)
	}
}

func TestAtomicUint64Ops(t *testing.T) {
	var v uint64
	AtomicStoreUint64(&v, math.MaxUint64)
	if got := AtomicLoadUint64(&v); got != math.MaxUint64 {
		t.Fatalf("LoadUint64 = %d", got)
	}
	if got := AtomicSubUint64(&v, 1); got != math.MaxUint64-1 {
		t.Fatalf("SubUint64 = %d", got)
	}
	AtomicStoreUint64(&v, 0b1010)
	if got := AtomicAndUint64(&v, 0b1100); got != 0b1000 {
		t.Fatalf("AndUint64 = %d", got)
	}
	if got := AtomicOrUint64(&v, 1); got != 0b1001 {
		t.Fatalf("OrUint64 = %d", got)
	}
	if got := AtomicXorUint64(&v, 0b1111); got != 0b0110 {
		t.Fatalf("XorUint64 = %d", got)
	}
	AtomicStoreUint64(&v, 12)
	if got := AtomicMulUint64(&v, 5); got != 60 {
		t.Fatalf("MulUint64 = %d", got)
	}
	if got := AtomicDivUint64(&v, 6); got != 10 {
		t.Fatalf("DivUint64 = %d", got)
	}
}

func TestAtomicUintptrOps(t *testing.T) {
	var v uintptr
	AtomicStoreUintptr(&v, ^uintptr(0))
	if got := AtomicLoadUintptr(&v); got != ^uintptr(0) {
		t.Fatalf("LoadUintptr = %d", got)
	}
	AtomicStoreUintptr(&v, 0b1010)
	if got := AtomicAndUintptr(&v, 0b1100); got != 0b1000 {
		t.Fatalf("AndUintptr = %d", got)
	}
	if got := AtomicOrUintptr(&v, 1); got != 0b1001 {
		t.Fatalf("OrUintptr = %d", got)
	}
	if got := AtomicXorUintptr(&v, 0b1111); got != 0b0110 {
		t.Fatalf("XorUintptr = %d", got)
	}
	AtomicStoreUintptr(&v, 7)
	if got := AtomicMulUintptr(&v, 6); got != 42 {
		t.Fatalf("MulUintptr = %d", got)
	}
	if got := AtomicDivUintptr(&v, 7); got != 6 {
		t.Fatalf("DivUintptr = %d", got)
	}
	if got := AtomicAddUintptr(&v, 2); got != 8 {
		t.Fatalf("AddUintptr = %d", got)
	}
	if got := AtomicSubUintptr(&v, 1); got != 7 {
		t.Fatalf("SubUintptr = %d", got)
	}
}

func TestAtomicFloat32Ops(t *testing.T) {
	var v float32
	AtomicStoreFloat32(&v, 1.5)
	if got := AtomicLoadFloat32(&v); got != 1.5 {
		t.Fatalf("LoadFloat32 = %v", got)
	}
	// Preserve a full-width, non-canonical NaN payload bit-for-bit.
	nanBits := uint32(0x7fc00001)
	AtomicStoreFloat32(&v, math.Float32frombits(nanBits))
	if got := math.Float32bits(AtomicLoadFloat32(&v)); got != nanBits {
		t.Fatalf("Float32 bit pattern = %#x, want %#x", got, nanBits)
	}
	AtomicStoreFloat32(&v, 1.5)
	if got := AtomicAddFloat32(&v, 0.5); got != 2 {
		t.Fatalf("AddFloat32 = %v", got)
	}
	if got := AtomicSubFloat32(&v, 0.5); got != 1.5 {
		t.Fatalf("SubFloat32 = %v", got)
	}
	if got := AtomicMulFloat32(&v, 4); got != 6 {
		t.Fatalf("MulFloat32 = %v", got)
	}
	if got := AtomicDivFloat32(&v, 3); got != 2 {
		t.Fatalf("DivFloat32 = %v", got)
	}
}

func TestAtomicFloat64Ops(t *testing.T) {
	var v float64
	AtomicStoreFloat64(&v, 1.5)
	if got := AtomicLoadFloat64(&v); got != 1.5 {
		t.Fatalf("LoadFloat64 = %v", got)
	}
	nanBits := uint64(0x7ff8000000000001)
	AtomicStoreFloat64(&v, math.Float64frombits(nanBits))
	if got := math.Float64bits(AtomicLoadFloat64(&v)); got != nanBits {
		t.Fatalf("Float64 bit pattern = %#x, want %#x", got, nanBits)
	}
	AtomicStoreFloat64(&v, 1.5)
	if got := AtomicAddFloat64(&v, 0.5); got != 2 {
		t.Fatalf("AddFloat64 = %v", got)
	}
	if got := AtomicSubFloat64(&v, 0.5); got != 1.5 {
		t.Fatalf("SubFloat64 = %v", got)
	}
	if got := AtomicMulFloat64(&v, 4); got != 6 {
		t.Fatalf("MulFloat64 = %v", got)
	}
	if got := AtomicDivFloat64(&v, 3); got != 2 {
		t.Fatalf("DivFloat64 = %v", got)
	}
}

func TestAtomic_ConcurrentIncrements(t *testing.T) {
	const goroutines = 8
	const per = 1000
	var (
		i     int
		i32   int32
		i64   int64
		u     uint
		u32   uint32
		u64   uint64
		up    uintptr
		f32   float32
		f64   float64
		mul64 int64 = 1
		div64 int64 = 1
	)

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < per; k++ {
				AtomicAddInt(&i, 1)
				AtomicAddInt32(&i32, 1)
				AtomicAddInt64(&i64, 1)
				AtomicAddUint(&u, 1)
				AtomicAddUint32(&u32, 1)
				AtomicAddUint64(&u64, 1)
				AtomicAddUintptr(&up, 1)
				AtomicAddFloat32(&f32, 1)
				AtomicAddFloat64(&f64, 1)
				AtomicMulInt64(&mul64, 1)
				AtomicDivInt64(&div64, 1)
			}
		}()
	}
	wg.Wait()

	want := goroutines * per
	if i != want || int(i32) != want || int(i64) != want ||
		int(u) != want || int(u32) != want || int(u64) != want || int(up) != want {
		t.Fatalf("integer counters: i=%d i32=%d i64=%d u=%d u32=%d u64=%d up=%d, want %d",
			i, i32, i64, u, u32, u64, up, want)
	}
	if f32 != float32(want) {
		t.Fatalf("f32=%v, want %d", f32, want)
	}
	if f64 != float64(want) {
		t.Fatalf("f64=%v, want %d", f64, want)
	}
	if mul64 != 1 || div64 != 1 {
		t.Fatalf("CAS ops changed constants: mul=%d div=%d", mul64, div64)
	}
}

func TestAtomic_ConcurrentBitOps(t *testing.T) {
	var v uint64
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				AtomicOrUint64(&v, 0)
				AtomicAndUint64(&v, ^uint64(0))
				AtomicXorUint64(&v, 0)
			}
		}()
	}
	wg.Wait()
	if v != 0 {
		t.Fatalf("identity bit ops changed v to %d", v)
	}
}
