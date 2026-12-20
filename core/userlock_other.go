//go:build !linux

package imecore

func lockUserFile(path string) (func(), error) { return func() {}, nil }
