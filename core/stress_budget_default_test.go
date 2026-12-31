//go:build !race

package imecore

import "time"

const stressAdversarialBudget = 200 * time.Millisecond
