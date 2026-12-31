//go:build linux || darwin

package mmap

import (
	"fmt"
	"math"
	"os"
	"syscall"
	"unsafe"
)

// ReadOnly maps a regular file read-only into the process address space using
// OS virtual memory with random-access hinting. Empty files return (nil, false, nil).
func ReadOnly(path string) (data []byte, mapped bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if fi.IsDir() {
		return nil, false, fmt.Errorf("mmap: %s is a directory", path)
	}
	if !fi.Mode().IsRegular() {
		return nil, false, fmt.Errorf("mmap: %s is not a regular file", path)
	}
	sz := fi.Size()
	if sz <= 0 {
		return nil, false, nil
	}
	if sz > math.MaxInt {
		return nil, false, fmt.Errorf("mmap: file %s too large (%d bytes)", path, sz)
	}

	b, err := syscall.Mmap(int(f.Fd()), 0, int(sz), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return nil, false, err
	}
	if len(b) > 0 {
		_, _, _ = syscall.Syscall(
			syscall.SYS_MADVISE,
			uintptr(unsafe.Pointer(&b[0])),
			uintptr(len(b)),
			uintptr(syscall.MADV_RANDOM),
		)
	}
	return b, true, nil
}

// Unmap releases a mapping returned by ReadOnly. Safe to call with mapped=false or nil data.
func Unmap(data []byte, mapped bool) error {
	if !mapped || len(data) == 0 {
		return nil
	}
	return syscall.Munmap(data)
}
