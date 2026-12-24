
// library_open.go holds openLibrary.

package gss

const canLoad = false

// openLibrary finds no library in a build that cannot load one.
var openLibrary = func() library { return nil }
