// Package mono is a monotonic clock fine enough to order events inside a race
// that lasts well under a millisecond.
package mono

import (
	"syscall"
	"time"
	"unsafe"
)

// On Windows time.Now reads the interrupt time, which can advance in steps of
// 0.5 to 15.6 ms. A two-buyer race fits inside one step, so use the
// performance counter.
var (
	kernel32  = syscall.NewLazyDLL("kernel32.dll")
	qpc       = kernel32.NewProc("QueryPerformanceCounter")
	frequency = queryFrequency()
)

func queryFrequency() int64 {
	var f int64
	kernel32.NewProc("QueryPerformanceFrequency").Call(uintptr(unsafe.Pointer(&f)))
	return f
}

// Now returns a reading that is only meaningful relative to another.
func Now() time.Duration {
	var c int64
	qpc.Call(uintptr(unsafe.Pointer(&c)))
	sec, rem := c/frequency, c%frequency
	return time.Duration(sec)*time.Second + time.Duration(rem*int64(time.Second)/frequency)
}
