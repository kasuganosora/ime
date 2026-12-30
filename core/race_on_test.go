//go:build race

package imecore

import "time"

const maxFullDictLoadLatency = 25 * time.Millisecond
