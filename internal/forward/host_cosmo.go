//go:build cosmo

// host_cosmo.go holds onDarwin.

package forward

import "runtime"

// onDarwin is true when the fat binary runs on macOS.
var onDarwin = runtime.CosmoHostOS() == "darwin"
