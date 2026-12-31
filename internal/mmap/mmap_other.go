//go:build !linux && !darwin && !windows

package mmap

import "os"

// ReadOnly falls back to os.ReadFile on platforms without OS mmap support.
func ReadOnly(path string) (data []byte, mapped bool, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	if len(b) == 0 {
		return nil, false, nil
	}
	return b, false, nil
}

// Unmap is a no-op when mapped is false.
func Unmap(data []byte, mapped bool) error {
	return nil
}
