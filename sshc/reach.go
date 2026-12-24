// reach.go opens the connection under ssh, with the socket settings of the config.

package sshc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wow-look-at-my/go-tmux/internal/forward"
	"github.com/wow-look-at-my/go-tmux/internal/names"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// reach opens the connection under ssh: over a jump host, through a proxy command, or straight to the host.
func reach(ctx context.Context, conf *sshconf.Config, o Options, through *Conn) (net.Conn, error) {
	address := net.JoinHostPort(conf.HostName, strconv.Itoa(conf.Port))
	if through != nil {
		return through.client.DialContext(ctx, "tcp", address)
	}
	if conf.Set("proxycommand") {
		if conf.Yes("proxyusefdpass") {
			return handed(ctx, conf, o)
		}
		return proxied(conf, o)
	}
	dialer := forward.HostDialer(conf)
	mark, err := marks(conf)
	if err != nil {
		return nil, failed(Program, "IPQoS: %w", err)
	}
	bind, err := binding(ctx, conf)
	if err != nil {
		return nil, err
	}
	dialer.ControlContext = func(_ context.Context, network, _ string, raw syscall.RawConn) error {
		var failure error
		err := raw.Control(func(fd uintptr) {
			six := strings.HasSuffix(network, "6")
			if mark >= 0 {
				level, option := syscall.IPPROTO_IP, syscall.IP_TOS
				if six {
					level, option = syscall.IPPROTO_IPV6, syscall.IPV6_TCLASS
				}
				if err := syscall.SetsockoptInt(int(fd), level, option, mark); err != nil {
					o.logf("%s: this machine does not set the IPQoS of the ssh config: %v", conf.Name, err)
				}
			}
			if bind != nil {
				failure = bind(int(fd), six)
			}
		})
		return errors.Join(err, failure)
	}
	tries, err := strconv.Atoi(conf.Value("connectionattempts"))
	if err != nil {
		return nil, failed(Program, "ConnectionAttempts: %w", err)
	}
	for {
		conn, err := names.Dial(ctx, dialer, conf.Network(), conf.HostName, strconv.Itoa(conf.Port))
		if err == nil {
			return conn, nil
		}
		if tries--; tries <= 0 {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(time.Second):
		}
	}
}

// binding is what gives a socket the local address of BindAddress or BindInterface. It is nil for a config with
// none of them.
func binding(ctx context.Context, conf *sshconf.Config) (func(fd int, six bool) error, error) {
	var local []netip.Addr
	name := conf.Value("bindaddress")
	switch {
	case name != "":
		found, err := names.Lookup(ctx, "tcp", name)
		if err != nil {
			return nil, failed(Network, "BindAddress: %w", err)
		}
		local = found.Addresses
	case conf.Set("bindinterface"):
		name = conf.Value("bindinterface")
		var err error
		if local, err = addressesOf(name); err != nil {
			return nil, failed(Network, "BindInterface: %w", err)
		}
	default:
		return nil, nil
	}
	return func(fd int, six bool) error {
		for _, address := range local {
			address = address.Unmap()
			if address.Is4() == six {
				continue
			}
			if !six {
				return syscall.Bind(fd, &syscall.SockaddrInet4{Addr: address.As4()})
			}
			return syscall.Bind(fd, &syscall.SockaddrInet6{Addr: address.As16(), ZoneId: zone(address.Zone())})
		}
		return fmt.Errorf("%s has no address of this family", name)
	}, nil
}

func zone(name string) uint32 {
	if found, err := net.InterfaceByName(name); err == nil {
		return uint32(found.Index)
	}
	number, _ := strconv.ParseUint(name, 10, 32)
	return uint32(number)
}

// addressesOf are the addresses of an interface. One that reaches only this machine or its own network is last.
func addressesOf(name string) ([]netip.Addr, error) {
	found, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	if found.Flags&net.FlagUp == 0 {
		return nil, fmt.Errorf("%s is down", name)
	}
	list, err := found.Addrs()
	if err != nil {
		return nil, err
	}
	var wide, near []netip.Addr
	for _, one := range list {
		prefix, err := netip.ParsePrefix(one.String())
		if err != nil {
			continue
		}
		address := prefix.Addr()
		switch {
		case address.Is6() && address.IsLinkLocalUnicast():
			near = append(near, address.WithZone(name))
		case address.IsLoopback():
			near = append(near, address)
		default:
			wide = append(wide, address)
		}
	}
	return append(wide, near...), nil
}

// The sessions on it are interactive, which ssh marks as ef where no config says otherwise.
func marks(conf *sshconf.Config) (int, error) {
	word := "ef"
	if list := conf.List("ipqos"); len(list) > 0 {
		word = strings.ToLower(list[0])
	}
	switch {
	case word == "none" || word == "lowdelay" || word == "throughput" || word == "reliability":
		return -1, nil
	case word == "ef":
		return 0xb8, nil
	case word == "va":
		return 0xb0, nil
	case word == "le":
		return 0x04, nil
	case len(word) == 3 && word[:2] == "cs" && word[2] >= '0' && word[2] <= '7':
		return int(word[2]-'0') << 5, nil
	case len(word) == 4 && word[:2] == "af" && word[2] >= '1' && word[2] <= '4' && word[3] >= '1' && word[3] <= '3':
		return int(word[2]-'0')<<5 | int(word[3]-'0')<<3, nil
	}
	digits, base := word, 10
	if hex, ok := strings.CutPrefix(word, "0x"); ok {
		digits, base = hex, 16
	}
	mark, err := strconv.ParseUint(digits, base, 8)
	if err != nil {
		return -1, fmt.Errorf("%q is not a mark", word)
	}
	return int(mark), nil
}
