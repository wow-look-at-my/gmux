// share.go opens what the config shares with a host besides sessions: the agent, X11, ports and a tunnel.

package sshc

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/internal/forward"
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
)

// quiet reports whether LogLevel leaves out what is no error.
func (s *signIn) quiet() bool {
	switch strings.ToLower(s.conf.Value("loglevel")) {
	case "quiet", "fatal", "error":
		return true
	}
	return false
}

// warnWeak tells the user of a key exchange that a quantum computer could open later.
func (s *signIn) warnWeak(kex string) {
	if s.quiet() || !s.conf.Yes("warnweakcrypto") || s.conf.Set("kexalgorithms") || strings.Contains(kex, "mlkem") || strings.Contains(kex, "sntrup") {
		return
	}
	s.tell("** WARNING: connection is not using a post-quantum key exchange algorithm.\n" +
		"** This session may be vulnerable to \"store now, decrypt later\" attacks.\n" +
		"** The server may need to be upgraded. See https://openssh.com/pq.html\n")
}

// share opens what a connection shares. A thing that does not open is a line of the log, or an error where the
// config has ExitOnForwardFailure.
func (c *Conn) share(ctx context.Context, s *signIn) error {
	conf, tunnel := c.conf, "NONE"
	idle, err := timeouts(conf)
	if err != nil {
		return failed(Program, "%w", err)
	}
	if idle != nil {
		c.client.SetChannelTimeouts(idle)
	}
	if !s.unsafe {
		if c.agent, err = forwardedAgent(conf); err != nil {
			return failed(Program, "ForwardAgent: %w", err)
		}
		c.serveAgent()
		o := forward.Options{Logf: func(format string, args ...any) {
			s.o.logf(conf.Name+": "+format, args...)
		}}
		if display := os.Getenv("DISPLAY"); conf.Yes("forwardx11") && display != "" {
			if c.x11, err = forward.NewX11(c.client, conf, display, o); err != nil {
				s.o.logf("%s: X11 is not forwarded: %v", conf.Name, err)
				if conf.Yes("exitonforwardfailure") {
					return failed(Network, "X11 forwarding: %w", err)
				}
			}
		}
		if s.o.Forwards {
			if tunnel, err = c.openForwards(o); err != nil {
				return failed(Network, "%w", err)
			}
		}
	}
	return localCommand(ctx, conf, s.o, tunnel)
}

// openForwards opens the ports and the tunnel of the config. It gives the name of the tunnel's interface.
func (c *Conn) openForwards(o forward.Options) (tunnel string, err error) {
	rules, err := forward.Rules(c.conf)
	if err != nil {
		return "", err
	}
	if c.forwards, err = forward.Open(c.client, c.conf, rules, o); err != nil {
		return "", err
	}
	tunnel = "NONE"
	switch c.conf.Value("tunnel") {
	case "", "no", "false":
		return tunnel, nil
	}
	opened, name, err := forward.OpenTunnel(c.client, c.conf, o)
	if err != nil {
		o.Logf("the tunnel is not open: %v", err)
		if c.conf.Yes("exitonforwardfailure") {
			return "", err
		}
		return tunnel, nil
	}
	c.tunnel = opened
	return name, nil
}

// unshare takes back what the connection shares.
func (c *Conn) unshare() {
	if l := c.lent.Load(); l != nil {
		l.server.Close()
		l.end()
	}
	if c.forwards != nil {
		c.forwards.Close()
	}
	if c.tunnel != nil {
		c.tunnel.Close()
	}
}

// allChannels is the name of the time for all channels together.
const allChannels = "global"

// timeouts are the idle times of ChannelTimeout, by a pattern for the kind of channel.
func timeouts(conf *sshconf.Config) (ssh.ChannelTimeouts, error) {
	type rule struct {
		pattern string
		limit   time.Duration
	}
	var rules []rule
	for _, word := range conf.List("channeltimeout") {
		if strings.EqualFold(word, "none") {
			continue
		}
		pattern, text, ok := strings.Cut(word, "=")
		limit, err := duration(text)
		if !ok || err != nil {
			return nil, fmt.Errorf("ChannelTimeout has no time in %q", word)
		}
		rules = append(rules, rule{pattern, limit})
	}
	if len(rules) == 0 {
		return nil, nil
	}
	return func(kind string) time.Duration {
		for _, one := range rules {
			// The time of all channels together counts only under its own name, and no pattern stands for it.
			if kind == allChannels && one.pattern == kind || kind != allChannels && sshconf.MatchPattern(kind, one.pattern) {
				return one.limit
			}
		}
		return 0
	}, nil
}
