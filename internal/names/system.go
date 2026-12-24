// system.go covers what the C library of the machine knows of names and Go does not.

package names

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/pty"
)

// nsswitch is the file that says where names come from. A test puts another in its place.
var nsswitch = "/etc/nsswitch.conf"

var errNoSource = errors.New("this machine has no other source of names")

// literal reads an address. An IPv4 address can have fewer than parts, as inet_aton takes it.
func literal(host string) (netip.Addr, bool) {
	if address, err := netip.ParseAddr(host); err == nil {
		return address, true
	}
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return netip.Addr{}, false
	}
	var value uint32
	for i, part := range parts {
		bits := 8
		if i == len(parts)-1 {
			// The last part fills what is left.
			bits = 32 - 8*i
		}
		number, err := strconv.ParseUint(part, 0, bits)
		if err != nil || strings.ContainsAny(part, "_bBoO") {
			return netip.Addr{}, false
		}
		value |= uint32(number) << (32 - 8*i - bits)
	}
	return netip.AddrFrom4([4]byte(binary.BigEndian.AppendUint32(nil, value))), true
}

// otherSources reports whether nsswitch.conf names a source that Go does not read, such as mdns or myhostname.
func otherSources() bool {
	text, err := os.ReadFile(nsswitch)
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(text)) {
		line, _, _ = strings.Cut(line, "#")
		sources, ok := strings.CutPrefix(strings.TrimSpace(line), "hosts:")
		if !ok {
			continue
		}
		return slices.ContainsFunc(strings.Fields(sources), func(word string) bool {
			return word != "files" && word != "dns" && !strings.ContainsAny(word, "[]=")
		})
	}
	return false
}

// system asks the C library for a name that neither the hosts file nor the DNS has.
func system(ctx context.Context, network, host string) (Host, error) {
	if !otherSources() || strings.HasPrefix(host, "-") {
		return Host{}, errNoSource
	}
	database := "ahosts" + map[string]string{"tcp4": "v4", "tcp6": "v6"}[network]
	out, err := pty.Output(exec.CommandContext(ctx, "getent", database, host))
	if err != nil {
		return Host{}, err
	}
	var found Host
	for line := range strings.Lines(string(out)) {
		words := strings.Fields(line)
		if len(words) == 0 {
			continue
		}
		address, err := netip.ParseAddr(words[0])
		if err != nil || address.Is4In6() || slices.Contains(found.Addresses, address) {
			continue
		}
		if found.Addresses = append(found.Addresses, address); len(words) > 2 && found.Canonical == "" {
			found.Canonical = strings.TrimSuffix(words[2], ".")
		}
	}
	if len(found.Addresses) == 0 {
		return Host{}, errNoSource
	}
	return found, nil
}
