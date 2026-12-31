package imecore

import "github.com/kasuganosora/ime/internal/mmap"

func mmapReadOnly(path string) (data []byte, mapped bool, err error) {
	return mmap.ReadOnly(path)
}

func munmapReadOnly(data []byte, mapped bool) error {
	return mmap.Unmap(data, mapped)
}
