//go:build !linux && !darwin && !windows

package imecore

import "os"

func mmapReadOnly(path string) (data []byte, mapped bool, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	if len(b) == 0 {
		return nil, false, nil
	}
	return b, false, nil
}

func munmapReadOnly(data []byte, mapped bool) error {
	return nil
}
