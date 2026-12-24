//go:build cosmo

// host_cosmo.go holds onDarwin.

package pty

import "runtime"

// onDarwin is true when the fat binary runs on macOS. The fork passes Apple's pty requests through, and no Linux one.
var onDarwin = runtime.CosmoHostOS() == "darwin"

// sysctl reads a value of macOS by its numbers. A value can grow between the question for its size and the read.
func sysctl(name ...uint32) ([]byte, bool) {
	size, ok := runtime.CosmoDarwinSysctl(name, nil)
	if !ok || size <= 0 {
		return nil, false
	}
	value := make([]byte, size+size/8+64)
	size, ok = runtime.CosmoDarwinSysctl(name, value)
	return value[:size], ok
}
