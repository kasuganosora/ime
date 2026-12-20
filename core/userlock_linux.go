package imecore

import (
	"fmt"
	"os"
	"syscall"
)

// Lock a stable sibling: the snapshot itself is replaced by rename.
func lockUserFile(path string) (func(), error) {
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot lock user dictionary %s: %w", path, err)
	}
	return func() { f.Close() }, nil
}
