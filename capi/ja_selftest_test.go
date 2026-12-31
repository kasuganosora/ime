//go:build capi_jatest

package main

import "testing"

func TestJapaneseCAPIEndToEnd(t *testing.T) {
	runJapaneseCAPISelfTest(t)
}
