//go:build !race

package ja

import "time"

const adversarialLatencyBudget = 200 * time.Millisecond
