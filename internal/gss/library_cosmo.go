//go:build cosmo.darwinlibrary

// library_cosmo.go holds framework.

package gss

import (
	"runtime"
	"sync"
)

// framework is the Kerberos library of macOS, which its ssh uses.
const framework = "/System/Library/Frameworks/GSS.framework/GSS"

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
		at = runtime.CosmoDarwinSymbol(l.handle, function)
		l.functions[function] = at
	}
	l.mu.Unlock()
	if at == 0 {
		return missing
	}
	return uint32(runtime.CosmoDarwinCall(at, args...))
}

const canLoad = true

// openLibrary returns nil on any system but macOS.
var openLibrary = sync.OnceValue(func() library {
	handle := runtime.CosmoDarwinLibrary(framework)
	if handle == 0 {
		return nil
	}
	return &frameworkLibrary{handle: handle, functions: map[string]uintptr{}}
})
