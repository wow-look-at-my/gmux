//go:build !cosmo

// host_other.go holds onDarwin.

package pty

import "runtime"

// onDarwin is true for a native macOS build.
var onDarwin = runtime.GOOS == "darwin"

// sysctl has no value here: gmux for macOS is the fat binary.
func sysctl(...uint32) ([]byte, bool) { return nil, false }
