//go:build !race

package imecore

import "time"

const maxFullDictLoadLatency = 5 * time.Millisecond
