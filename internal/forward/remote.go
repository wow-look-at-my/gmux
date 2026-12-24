// remote.go has the host listen, and connects each channel it opens to its target here.

package forward

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/wow-look-at-my/go-tmux/sshc/wire"
)

var errRefused = errors.New("the host refused it")

// boundHost is the address of a remote forward as the host is told it, and as it names it later.
func boundHost(rule Rule) string {
	switch rule.ListenHost {
	case "":
		return "localhost"
	case "*":
		return ""
	}
	return rule.ListenHost
}

// spot is the payload of a request about a place where the host listens.
func spot(rule Rule) []byte {
	if rule.ListenPath != "" {
		return wire.Marshal(struct{ Path string }{rule.ListenPath})
	}
	return wire.Marshal(struct {
		Host string
		Port uint32
	}{boundHost(rule), uint32(rule.ListenPort)})
}

// ask has the host start one remote forward.
func (f *Forwards) ask(rule Rule) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	kind := "tcpip-forward"
	if rule.ListenPath != "" {
		kind = "streamlocal-forward@openssh.com"
	}
	ok, reply, err := f.client.SendRequest(kind, true, spot(rule))
	if err != nil {
		return failed("remote", rule, err)
	}
	if !ok {
		return failed("remote", rule, errRefused)
	}
	if rule.ListenPath == "" && rule.ListenPort == 0 {
		var given struct{ Port uint32 }
		if err := wire.Unmarshal(reply, &given); err != nil || given.Port == 0 || given.Port > 0xffff {
			return failed("remote", rule, fmt.Errorf("the host gave no port"))
		}
		rule.ListenPort = int(given.Port)
		f.logf("Allocated port %d for remote forward to %s", rule.ListenPort, rule.target())
	}
	f.bound = append(f.bound, rule)
	return nil
}

// takeBack has the host end the remote forwards. No channel of theirs comes after its answer.
func (f *Forwards) takeBack() {
	for _, rule := range f.Bound() {
		if !rule.remote() {
			continue
		}
		kind := "cancel-tcpip-forward"
		if rule.ListenPath != "" {
			kind = "cancel-streamlocal-forward@openssh.com"
		}
		if _, _, err := f.client.SendRequest(kind, true, spot(rule)); err != nil {
			break
		}
	}
	f.mu.Lock()
	f.bound = nil
	f.mu.Unlock()
}

// answer takes the channels of one type that the host opens. Their end is the end of the connection.
func (f *Forwards) answer(opens <-chan wire.NewChannel) {
	for {
		select {
		case open, ok := <-opens:
			if !ok {
				f.end()
				return
			}
			// The rule of a channel can still wait for the host, and only this loop lets its answer through.
			f.work.Go(func() { f.inward(open) })
		case <-f.quit:
			for len(opens) > 0 {
				if open, ok := <-opens; ok {
					_ = open.Reject(wire.Prohibited, "open failed")
				}
			}
			return
		}
	}
}

// inward carries a channel the host opened to the target of its rule.
func (f *Forwards) inward(open wire.NewChannel) {
	rule, err := f.ruleOf(open)
	if err != nil {
		f.logf("WARNING: %v", err)
		_ = open.Reject(wire.Prohibited, "open failed")
		return
	}
	if rule.socks() {
		f.inwardSocks(open, rule)
		return
	}
	conn, err := f.connect(rule)
	if err != nil {
		f.logf("connect to %s failed: %v", rule.target(), err)
		_ = open.Reject(wire.ConnectionFailed, "Connection failed")
		return
	}
	defer conn.Close()
	channel, requests, err := open.Accept()
	if err != nil {
		return
	}
	join(f.ctx, conn, conn, far{channel, channel, requests})
}

func (f *Forwards) connect(rule Rule) (net.Conn, error) {
	if rule.Path != "" {
		return (&net.Dialer{}).DialContext(f.ctx, "unix", socketPath(rule.Path))
	}
	return f.dial(rule.Host, rule.Port)
}

// inwardSocks takes the channel first, because the target is in what it sends.
func (f *Forwards) inwardSocks(open wire.NewChannel, rule Rule) {
	channel, requests, err := open.Accept()
	if err != nil {
		return
	}
	drop := func() {
		channel.Close()
		refuse(requests)
	}
	stop := context.AfterFunc(f.ctx, func() { channel.Close() })
	in := bufio.NewReader(channel)
	to, err := readSocks(in, channel)
	stop()
	if err != nil {
		drop()
		return
	}
	if !f.permitted(to.host, to.port) {
		f.logf("%s: PermitRemoteOpen does not permit %s port %d", rule.listens(), to.host, to.port)
		drop()
		return
	}
	conn, err := f.dial(to.host, to.port)
	if err != nil {
		f.logf("connect to %s port %d failed: %v", to.host, to.port, err)
		drop()
		return
	}
	defer conn.Close()
	if _, err := channel.Write(to.granted); err != nil {
		drop()
		return
	}
	join(f.ctx, conn, conn, far{channel, in, requests})
}

func (f *Forwards) permitted(host string, port int) bool {
	for _, one := range f.permits {
		if one.allows(host, port) {
			return true
		}
	}
	return f.everywhere
}

// ruleOf finds the remote forward a channel belongs to, by where the host says it listens.
func (f *Forwards) ruleOf(open wire.NewChannel) (Rule, error) {
	var path, host string
	var port uint32
	if open.ChannelType() == "forwarded-tcpip" {
		var from struct {
			Host   string
			Port   uint32
			Origin string
			From   uint32
		}
		if err := wire.Unmarshal(open.ExtraData(), &from); err != nil {
			return Rule{}, err
		}
		host, port = from.Host, from.Port
	} else {
		var from struct{ Path, Reserved string }
		if err := wire.Unmarshal(open.ExtraData(), &from); err != nil {
			return Rule{}, err
		}
		path = from.Path
	}
	for _, rule := range f.Bound() {
		if !rule.remote() || rule.ListenPath != path {
			continue
		}
		if path != "" || boundHost(rule) == host && uint32(rule.ListenPort) == port {
			return rule, nil
		}
	}
	return Rule{}, fmt.Errorf("the host opened a forward nobody asked for: %s port %d%s", host, port, path)
}
