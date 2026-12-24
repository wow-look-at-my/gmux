//go:build cosmo

// library_cosmo.go holds framework.

package gss

import (
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

// framework is the Kerberos library of macOS, which its ssh uses.
const framework = "/System/Library/Frameworks/GSS.framework/GSS"

// The call of the toolchain that reaches a library of macOS, and its operations. A toolchain without it answers ENOSYS.
const (
	hostlibCall = 0x636f736d

	hostlibOpen   = 1
	hostlibSymbol = 2
	hostlibRun    = 3
)

// hostlib keeps what an argument points to on the heap, where it does not move.
//
//go:uintptrescapes
func hostlib(operation, a, b, c uintptr) (uintptr, syscall.Errno) {
	if !onDarwin() || runtime.GOARCH != "arm64" {
		return 0, syscall.ENOSYS
	}
	r, _, err := syscall.Syscall6(hostlibCall, operation, a, b, c, 0, 0)
	return r, err
}

// canLoad is true when the toolchain of this build can load a library here.
func canLoad() bool {
	_, err := hostlib(0, 0, 0, 0)
	return err != syscall.ENOSYS
}

func cString(text string) *byte { return &append([]byte(text), 0)[0] }

// frameworkLibrary calls the functions of the framework.
type frameworkLibrary struct {
	handle    uintptr
	mu        sync.Mutex
	functions map[string]uintptr
}

func (l *frameworkLibrary) call(function string, args ...uintptr) uint32 {
	l.mu.Lock()
	at, ok := l.functions[function]
	if !ok {
		at, _ = hostlib(hostlibSymbol, l.handle, uintptr(unsafe.Pointer(cString(function))), 0)
		l.functions[function] = at
	}
	l.mu.Unlock()
	if at == 0 {
		return missing
	}
	result, err := hostlib(hostlibRun, at, uintptr(unsafe.Pointer(&args[0])), uintptr(len(args)))
	if err != 0 {
		return missing
	}
	return uint32(result)
}

// openLibrary returns nil on any system but macOS, and where the toolchain cannot load a library.
var openLibrary = sync.OnceValue(func() library {
	handle, err := hostlib(hostlibOpen, uintptr(unsafe.Pointer(cString(framework))), 0, 0)
	if err != 0 {
		return nil
	}
	return &frameworkLibrary{handle: handle, functions: map[string]uintptr{}}
})
