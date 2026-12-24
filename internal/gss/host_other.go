//go:build !cosmo

// host_other.go holds onDarwin.

package gss

import "runtime"

// onDarwin is true for a native macOS build.
func onDarwin() bool { return runtime.GOOS == "darwin" }
