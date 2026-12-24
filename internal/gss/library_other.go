//go:build !cosmo.darwinlibrary

// library_other.go holds openLibrary.

package gss

const canLoad = false

// openLibrary finds no library in a build that cannot load one.
var openLibrary = func() library { return nil }
