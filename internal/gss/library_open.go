//go:build !cosmo

// library_open.go holds openLibrary.

package gss

func canLoad() bool { return false }

// openLibrary finds no library in a build that cannot load one.
var openLibrary = func() library { return nil }
