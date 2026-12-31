//go:build race

package imecore

import "time"

// Go's race detector adds 5x-10x CPU instrumentation overhead on shared CI
// runners running packages in parallel.
const stressAdversarialBudget = 1000 * time.Millisecond
