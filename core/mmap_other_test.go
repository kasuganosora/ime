//go:build !windows && !linux

package imecore

import (
	"testing"
	"time"
)

func monoNow() time.Time { return time.Now() }

func monoSince(start time.Time) time.Duration { return time.Since(start) }

func processPrivateMemoryBytes(t *testing.T) (uint64, bool) {
	t.Helper()
	return 0, false
}

func processHandleCount(t *testing.T) (uint32, bool) {
	t.Helper()
	return 0, false
}

func assertNoMappedPathVMAs(t *testing.T, _ string) {
	t.Helper()
}

func prepareDictDirForBenchmark(t *testing.T, dir string, _ []string) string {
	t.Helper()
	return dir
}
