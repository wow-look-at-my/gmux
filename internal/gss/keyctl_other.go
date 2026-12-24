//go:build !linux

// keyctl_other.go holds errNoKeyrings.

package gss

import "errors"

// errNoKeyrings is what every question about a keyring gets on this system.
var errNoKeyrings = errors.New("only Linux has kernel keyrings")

type kernelKeys struct{}

func (kernelKeys) anchor(string, int) (int, error)             { return 0, errNoKeyrings }
func (kernelKeys) search(int, string, string) (int, error)     { return 0, errNoKeyrings }
func (kernelKeys) read(int) ([]byte, error)                    { return nil, errNoKeyrings }
func (kernelKeys) describe(int) (kind, name string, err error) { return "", "", errNoKeyrings }
