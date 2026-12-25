// Package names finds the addresses of a host as the system finds them.
package names

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
)

// Host is what a name stands for.
type Host struct {
	Addresses []netip.Addr
	// Canonical is the name at the end of the aliases, with no dot at its end. It is empty when nothing says it.
	Canonical string
}

// Lookup finds a host. network is tcp, tcp4 or tcp6, and says which kind of address counts.
func Lookup(ctx context.Context, network, host string) (Host, error) {
	if address, ok := literal(host); ok {
		return Host{Addresses: []netip.Addr{address}, Canonical: host}, nil
	}
	found, err := asked(ctx, network, host)
	if !errors.Is(err, errNoResponder) {
		return found, err
	}
	kind := "ip" + strings.TrimPrefix(network, "tcp")
	if found.Addresses, err = net.DefaultResolver.LookupNetIP(ctx, kind, host); err != nil {
		if found, failure := system(ctx, network, host); failure == nil {
			return found, nil
		}
		return Host{}, err
	}
	for i, address := range found.Addresses {
		found.Addresses[i] = address.Unmap()
	}
	// A host file has names with no alias, so an error here says nothing.
	if canonical, err := net.DefaultResolver.LookupCNAME(ctx, host); err == nil {
		found.Canonical = strings.TrimSuffix(canonical, ".")
	}
	return found, nil
}
