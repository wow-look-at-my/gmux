// keepalive.go sets the keepalives of TCP on the sockets of an ssh config.

package forward

import (
	"net"
	"strings"

	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// systemKeepAlive leaves the times of the keepalives to the system, as ssh does.
var systemKeepAlive = net.KeepAliveConfig{Enable: true, Idle: -1, Interval: -1, Count: -1}

// HostDialer makes the connection to the host itself, with the keepalives that TCPKeepAlive asks for.
func HostDialer(conf *sshconf.Config) *net.Dialer {
	return dialer(conf.Yes("tcpkeepalive") || strings.EqualFold(conf.Value("tcpkeepalive"), "transport") || everySocket(conf))
}

// socketDialer is for the target of a forward and for the X server.
func socketDialer(conf *sshconf.Config) *net.Dialer { return dialer(everySocket(conf)) }

// everySocket reports whether the sockets of the forwards have keepalives as well as the host's.
func everySocket(conf *sshconf.Config) bool {
	return strings.EqualFold(conf.Value("tcpkeepalive"), "all")
}

func dialer(keep bool) *net.Dialer {
	d := &net.Dialer{KeepAlive: -1}
	if keep {
		d.KeepAliveConfig = systemKeepAlive
	}
	return d
}

func listenConfig(conf *sshconf.Config) *net.ListenConfig {
	l := &net.ListenConfig{KeepAlive: -1}
	if everySocket(conf) {
		l.KeepAliveConfig = systemKeepAlive
	}
	return l
}
