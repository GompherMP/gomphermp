package runtime

// This file backs the //gompher atomic directive. Go's sync/atomic package
// exposes lock-free operations only for fixed-width types. The helpers below
// bridge that gap for the platform-dependent int/uint/uintptr types, and add
// the read-modify-write operations (And, Or, Xor, Mul, Div) and floating-point
// operations that OpenMP exposes but sync/atomic does not.
//
// Everything here is safe on both 32-bit and 64-bit platforms. The int/uint
// helpers dispatch on the compile-time width of the platform word; they never
// unconditionally reinterpret an *int as an *int64.

import (
	"math"
	"sync/atomic"
	"unsafe"
)

// intSize is 32 on 32-bit platforms and 64 on 64-bit platforms. Because it is
// an untyped constant, the branches below fold away at compile time.
const intSize = 32 << (^uint(0) >> 63)

// ---------------------------------------------------------------------------
// int
// ---------------------------------------------------------------------------

// AtomicAddInt atomically adds delta to *p and returns the new value.
func AtomicAddInt(p *int, delta int) int {
	if intSize == 64 {
		return int(atomic.AddInt64((*int64)(unsafe.Pointer(p)), int64(delta)))
	}
	return int(atomic.AddInt32((*int32)(unsafe.Pointer(p)), int32(delta)))
}

// AtomicSubInt atomically subtracts delta from *p and returns the new value.
func AtomicSubInt(p *int, delta int) int {
	if intSize == 64 {
		return int(atomic.AddInt64((*int64)(unsafe.Pointer(p)), -int64(delta)))
	}
	return int(atomic.AddInt32((*int32)(unsafe.Pointer(p)), -int32(delta)))
}

// AtomicLoadInt atomically reads *p.
func AtomicLoadInt(p *int) int {
	if intSize == 64 {
		return int(atomic.LoadInt64((*int64)(unsafe.Pointer(p))))
	}
	return int(atomic.LoadInt32((*int32)(unsafe.Pointer(p))))
}

// AtomicStoreInt atomically writes v to *p.
func AtomicStoreInt(p *int, v int) {
	if intSize == 64 {
		atomic.StoreInt64((*int64)(unsafe.Pointer(p)), int64(v))
		return
	}
	atomic.StoreInt32((*int32)(unsafe.Pointer(p)), int32(v))
}

// AtomicAndInt atomically applies p &= v and returns the new value.
func AtomicAndInt(p *int, v int) int {
	if intSize == 64 {
		return int(casInt64((*int64)(unsafe.Pointer(p)), func(old int64) int64 { return old & int64(v) }))
	}
	return int(casInt32((*int32)(unsafe.Pointer(p)), func(old int32) int32 { return old & int32(v) }))
}

// AtomicOrInt atomically applies p |= v and returns the new value.
func AtomicOrInt(p *int, v int) int {
	if intSize == 64 {
		return int(casInt64((*int64)(unsafe.Pointer(p)), func(old int64) int64 { return old | int64(v) }))
	}
	return int(casInt32((*int32)(unsafe.Pointer(p)), func(old int32) int32 { return old | int32(v) }))
}

// AtomicXorInt atomically applies p ^= v and returns the new value.
func AtomicXorInt(p *int, v int) int {
	if intSize == 64 {
		return int(casInt64((*int64)(unsafe.Pointer(p)), func(old int64) int64 { return old ^ int64(v) }))
	}
	return int(casInt32((*int32)(unsafe.Pointer(p)), func(old int32) int32 { return old ^ int32(v) }))
}

// AtomicMulInt atomically applies p *= v and returns the new value.
func AtomicMulInt(p *int, v int) int {
	if intSize == 64 {
		return int(casInt64((*int64)(unsafe.Pointer(p)), func(old int64) int64 { return old * int64(v) }))
	}
	return int(casInt32((*int32)(unsafe.Pointer(p)), func(old int32) int32 { return old * int32(v) }))
}

// AtomicDivInt atomically applies p /= v and returns the new value. It panics
// on division by zero, exactly like the / operator.
func AtomicDivInt(p *int, v int) int {
	if intSize == 64 {
		return int(casInt64((*int64)(unsafe.Pointer(p)), func(old int64) int64 { return old / int64(v) }))
	}
	return int(casInt32((*int32)(unsafe.Pointer(p)), func(old int32) int32 { return old / int32(v) }))
}

// ---------------------------------------------------------------------------
// int32
// ---------------------------------------------------------------------------

func AtomicAddInt32(p *int32, delta int32) int32 { return atomic.AddInt32(p, delta) }
func AtomicSubInt32(p *int32, delta int32) int32 { return atomic.AddInt32(p, -delta) }
func AtomicLoadInt32(p *int32) int32             { return atomic.LoadInt32(p) }
func AtomicStoreInt32(p *int32, v int32)         { atomic.StoreInt32(p, v) }
func AtomicAndInt32(p *int32, v int32) int32 {
	return casInt32(p, func(old int32) int32 { return old & v })
}

func AtomicOrInt32(p *int32, v int32) int32 {
	return casInt32(p, func(old int32) int32 { return old | v })
}

func AtomicXorInt32(p *int32, v int32) int32 {
	return casInt32(p, func(old int32) int32 { return old ^ v })
}

func AtomicMulInt32(p *int32, v int32) int32 {
	return casInt32(p, func(old int32) int32 { return old * v })
}

func AtomicDivInt32(p *int32, v int32) int32 {
	return casInt32(p, func(old int32) int32 { return old / v })
}

// ---------------------------------------------------------------------------
// int64
// ---------------------------------------------------------------------------

func AtomicAddInt64(p *int64, delta int64) int64 { return atomic.AddInt64(p, delta) }
func AtomicSubInt64(p *int64, delta int64) int64 { return atomic.AddInt64(p, -delta) }
func AtomicLoadInt64(p *int64) int64             { return atomic.LoadInt64(p) }
func AtomicStoreInt64(p *int64, v int64)         { atomic.StoreInt64(p, v) }
func AtomicAndInt64(p *int64, v int64) int64 {
	return casInt64(p, func(old int64) int64 { return old & v })
}

func AtomicOrInt64(p *int64, v int64) int64 {
	return casInt64(p, func(old int64) int64 { return old | v })
}

func AtomicXorInt64(p *int64, v int64) int64 {
	return casInt64(p, func(old int64) int64 { return old ^ v })
}

func AtomicMulInt64(p *int64, v int64) int64 {
	return casInt64(p, func(old int64) int64 { return old * v })
}

func AtomicDivInt64(p *int64, v int64) int64 {
	return casInt64(p, func(old int64) int64 { return old / v })
}

// ---------------------------------------------------------------------------
// uint
// ---------------------------------------------------------------------------

func AtomicAddUint(p *uint, delta uint) uint {
	if intSize == 64 {
		return uint(atomic.AddUint64((*uint64)(unsafe.Pointer(p)), uint64(delta)))
	}
	return uint(atomic.AddUint32((*uint32)(unsafe.Pointer(p)), uint32(delta)))
}

func AtomicSubUint(p *uint, delta uint) uint {
	if intSize == 64 {
		return uint(atomic.AddUint64((*uint64)(unsafe.Pointer(p)), -uint64(delta)))
	}
	return uint(atomic.AddUint32((*uint32)(unsafe.Pointer(p)), -uint32(delta)))
}

func AtomicLoadUint(p *uint) uint {
	if intSize == 64 {
		return uint(atomic.LoadUint64((*uint64)(unsafe.Pointer(p))))
	}
	return uint(atomic.LoadUint32((*uint32)(unsafe.Pointer(p))))
}

func AtomicStoreUint(p *uint, v uint) {
	if intSize == 64 {
		atomic.StoreUint64((*uint64)(unsafe.Pointer(p)), uint64(v))
		return
	}
	atomic.StoreUint32((*uint32)(unsafe.Pointer(p)), uint32(v))
}

func AtomicAndUint(p *uint, v uint) uint {
	if intSize == 64 {
		return uint(casUint64((*uint64)(unsafe.Pointer(p)), func(old uint64) uint64 { return old & uint64(v) }))
	}
	return uint(casUint32((*uint32)(unsafe.Pointer(p)), func(old uint32) uint32 { return old & uint32(v) }))
}

func AtomicOrUint(p *uint, v uint) uint {
	if intSize == 64 {
		return uint(casUint64((*uint64)(unsafe.Pointer(p)), func(old uint64) uint64 { return old | uint64(v) }))
	}
	return uint(casUint32((*uint32)(unsafe.Pointer(p)), func(old uint32) uint32 { return old | uint32(v) }))
}

func AtomicXorUint(p *uint, v uint) uint {
	if intSize == 64 {
		return uint(casUint64((*uint64)(unsafe.Pointer(p)), func(old uint64) uint64 { return old ^ uint64(v) }))
	}
	return uint(casUint32((*uint32)(unsafe.Pointer(p)), func(old uint32) uint32 { return old ^ uint32(v) }))
}

func AtomicMulUint(p *uint, v uint) uint {
	if intSize == 64 {
		return uint(casUint64((*uint64)(unsafe.Pointer(p)), func(old uint64) uint64 { return old * uint64(v) }))
	}
	return uint(casUint32((*uint32)(unsafe.Pointer(p)), func(old uint32) uint32 { return old * uint32(v) }))
}

func AtomicDivUint(p *uint, v uint) uint {
	if intSize == 64 {
		return uint(casUint64((*uint64)(unsafe.Pointer(p)), func(old uint64) uint64 { return old / uint64(v) }))
	}
	return uint(casUint32((*uint32)(unsafe.Pointer(p)), func(old uint32) uint32 { return old / uint32(v) }))
}

// ---------------------------------------------------------------------------
// uint32
// ---------------------------------------------------------------------------

func AtomicAddUint32(p *uint32, delta uint32) uint32 { return atomic.AddUint32(p, delta) }
func AtomicSubUint32(p *uint32, delta uint32) uint32 { return atomic.AddUint32(p, -delta) }
func AtomicLoadUint32(p *uint32) uint32              { return atomic.LoadUint32(p) }
func AtomicStoreUint32(p *uint32, v uint32)          { atomic.StoreUint32(p, v) }
func AtomicAndUint32(p *uint32, v uint32) uint32 {
	return casUint32(p, func(old uint32) uint32 { return old & v })
}

func AtomicOrUint32(p *uint32, v uint32) uint32 {
	return casUint32(p, func(old uint32) uint32 { return old | v })
}

func AtomicXorUint32(p *uint32, v uint32) uint32 {
	return casUint32(p, func(old uint32) uint32 { return old ^ v })
}

func AtomicMulUint32(p *uint32, v uint32) uint32 {
	return casUint32(p, func(old uint32) uint32 { return old * v })
}

func AtomicDivUint32(p *uint32, v uint32) uint32 {
	return casUint32(p, func(old uint32) uint32 { return old / v })
}

// ---------------------------------------------------------------------------
// uint64
// ---------------------------------------------------------------------------

func AtomicAddUint64(p *uint64, delta uint64) uint64 { return atomic.AddUint64(p, delta) }
func AtomicSubUint64(p *uint64, delta uint64) uint64 { return atomic.AddUint64(p, -delta) }
func AtomicLoadUint64(p *uint64) uint64              { return atomic.LoadUint64(p) }
func AtomicStoreUint64(p *uint64, v uint64)          { atomic.StoreUint64(p, v) }
func AtomicAndUint64(p *uint64, v uint64) uint64 {
	return casUint64(p, func(old uint64) uint64 { return old & v })
}

func AtomicOrUint64(p *uint64, v uint64) uint64 {
	return casUint64(p, func(old uint64) uint64 { return old | v })
}

func AtomicXorUint64(p *uint64, v uint64) uint64 {
	return casUint64(p, func(old uint64) uint64 { return old ^ v })
}

func AtomicMulUint64(p *uint64, v uint64) uint64 {
	return casUint64(p, func(old uint64) uint64 { return old * v })
}

func AtomicDivUint64(p *uint64, v uint64) uint64 {
	return casUint64(p, func(old uint64) uint64 { return old / v })
}

// ---------------------------------------------------------------------------
// uintptr
// ---------------------------------------------------------------------------

func AtomicAddUintptr(p *uintptr, delta uintptr) uintptr { return atomic.AddUintptr(p, delta) }
func AtomicSubUintptr(p *uintptr, delta uintptr) uintptr { return atomic.AddUintptr(p, -delta) }
func AtomicLoadUintptr(p *uintptr) uintptr               { return atomic.LoadUintptr(p) }
func AtomicStoreUintptr(p *uintptr, v uintptr)           { atomic.StoreUintptr(p, v) }
func AtomicAndUintptr(p *uintptr, v uintptr) uintptr {
	return casUintptr(p, func(old uintptr) uintptr { return old & v })
}
func AtomicOrUintptr(p *uintptr, v uintptr) uintptr {
	return casUintptr(p, func(old uintptr) uintptr { return old | v })
}

func AtomicXorUintptr(p *uintptr, v uintptr) uintptr {
	return casUintptr(p, func(old uintptr) uintptr { return old ^ v })
}

func AtomicMulUintptr(p *uintptr, v uintptr) uintptr {
	return casUintptr(p, func(old uintptr) uintptr { return old * v })
}

func AtomicDivUintptr(p *uintptr, v uintptr) uintptr {
	return casUintptr(p, func(old uintptr) uintptr { return old / v })
}

// ---------------------------------------------------------------------------
// float32
// ---------------------------------------------------------------------------

func AtomicLoadFloat32(p *float32) float32 {
	return math.Float32frombits(atomic.LoadUint32((*uint32)(unsafe.Pointer(p))))
}

func AtomicStoreFloat32(p *float32, v float32) {
	atomic.StoreUint32((*uint32)(unsafe.Pointer(p)), math.Float32bits(v))
}

func AtomicAddFloat32(p *float32, delta float32) float32 {
	return casFloat32(p, func(old float32) float32 { return old + delta })
}

func AtomicSubFloat32(p *float32, delta float32) float32 {
	return casFloat32(p, func(old float32) float32 { return old - delta })
}

func AtomicMulFloat32(p *float32, v float32) float32 {
	return casFloat32(p, func(old float32) float32 { return old * v })
}

func AtomicDivFloat32(p *float32, v float32) float32 {
	return casFloat32(p, func(old float32) float32 { return old / v })
}

// ---------------------------------------------------------------------------
// float64
// ---------------------------------------------------------------------------

func AtomicLoadFloat64(p *float64) float64 {
	return math.Float64frombits(atomic.LoadUint64((*uint64)(unsafe.Pointer(p))))
}

func AtomicStoreFloat64(p *float64, v float64) {
	atomic.StoreUint64((*uint64)(unsafe.Pointer(p)), math.Float64bits(v))
}

func AtomicAddFloat64(p *float64, delta float64) float64 {
	return casFloat64(p, func(old float64) float64 { return old + delta })
}

func AtomicSubFloat64(p *float64, delta float64) float64 {
	return casFloat64(p, func(old float64) float64 { return old - delta })
}

func AtomicMulFloat64(p *float64, v float64) float64 {
	return casFloat64(p, func(old float64) float64 { return old * v })
}

func AtomicDivFloat64(p *float64, v float64) float64 {
	return casFloat64(p, func(old float64) float64 { return old / v })
}

// ---------------------------------------------------------------------------
// CAS helpers
// ---------------------------------------------------------------------------

func casInt32(p *int32, f func(int32) int32) int32 {
	for {
		old := atomic.LoadInt32(p)
		nv := f(old)
		if atomic.CompareAndSwapInt32(p, old, nv) {
			return nv
		}
	}
}

func casInt64(p *int64, f func(int64) int64) int64 {
	for {
		old := atomic.LoadInt64(p)
		nv := f(old)
		if atomic.CompareAndSwapInt64(p, old, nv) {
			return nv
		}
	}
}

func casUint32(p *uint32, f func(uint32) uint32) uint32 {
	for {
		old := atomic.LoadUint32(p)
		nv := f(old)
		if atomic.CompareAndSwapUint32(p, old, nv) {
			return nv
		}
	}
}

func casUint64(p *uint64, f func(uint64) uint64) uint64 {
	for {
		old := atomic.LoadUint64(p)
		nv := f(old)
		if atomic.CompareAndSwapUint64(p, old, nv) {
			return nv
		}
	}
}

func casUintptr(p *uintptr, f func(uintptr) uintptr) uintptr {
	for {
		old := atomic.LoadUintptr(p)
		nv := f(old)
		if atomic.CompareAndSwapUintptr(p, old, nv) {
			return nv
		}
	}
}

func casFloat32(p *float32, f func(float32) float32) float32 {
	up := (*uint32)(unsafe.Pointer(p))
	for {
		oldBits := atomic.LoadUint32(up)
		nv := f(math.Float32frombits(oldBits))
		if atomic.CompareAndSwapUint32(up, oldBits, math.Float32bits(nv)) {
			return nv
		}
	}
}

func casFloat64(p *float64, f func(float64) float64) float64 {
	up := (*uint64)(unsafe.Pointer(p))
	for {
		oldBits := atomic.LoadUint64(up)
		nv := f(math.Float64frombits(oldBits))
		if atomic.CompareAndSwapUint64(up, oldBits, math.Float64bits(nv)) {
			return nv
		}
	}
}
