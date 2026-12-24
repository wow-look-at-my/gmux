//go:build cosmo

// host_cosmo.go holds onDarwin.

package gss

import "runtime"

// onDarwin is true when the fat binary runs on macOS.
func onDarwin() bool { return runtime.CosmoHostOS() == "darwin" }
