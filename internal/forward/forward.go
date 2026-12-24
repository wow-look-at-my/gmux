// forward.go opens the forwards of a connection and takes them back.

package forward

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/sshc/wire"

	"github.com/wow-look-at-my/go-tmux/internal/names"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// closeWait bounds how long Close waits for a host that does not answer.
const closeWait = 2 * time.Second

// acceptPause is how long a listener rests after an error, as long as ssh has it rest.
const acceptPause = time.Second

// Options are what the caller adds to the config.
type Options struct {
	// Logf takes a line for the user. Nil drops it.
	Logf func(format string, args ...any)
}

func (o Options) logf(format string, args ...any) {
	if o.Logf != nil {
		o.Logf(format, args...)
	}
}

// Forwards are the forwards of one connection.
type Forwards struct {
	logf   func(format string, args ...any)
	client *wire.Client
	conf   *sshconf.Config

	permits []permit
	// everywhere is true when the config does not bound the targets of a remote SOCKS forward.
	everywhere bool

	// ctx ends with the connection, or with Close.
	ctx     context.Context
	end     context.CancelFunc
	work    sync.WaitGroup
	closing sync.Once
	// quit ends the answers to the channels of the host.
	quit chan struct{}

	// mu guards bound. A remote forward holds it while the host is asked, so its first connection finds it.
	mu    sync.Mutex
	bound []Rule
}

// Open starts the forwards on a connection. A forward that fails is an error only with ExitOnForwardFailure.
// Otherwise a forward that fails is a line of the log, as in ssh. Close ends the listeners and takes the remote ones
// back. A connection takes one Open.
func Open(client *wire.Client, conf *sshconf.Config, rules []Rule, o Options) (*Forwards, error) {
	f := &Forwards{logf: o.logf, client: client, conf: conf, quit: make(chan struct{})}
	f.ctx, f.end = context.WithCancel(context.Background())
	if len(rules) == 0 {
		return f, nil
	}
	var err error
	if f.permits, f.everywhere, err = permits(conf); err != nil {
		f.end()
		return nil, err
	}
	// This type is taken for local forwards too: its end is how they learn that the connection is over.
	types := []string{"forwarded-tcpip"}
	if slices.ContainsFunc(rules, func(r Rule) bool { return r.remote() && r.ListenPath != "" }) {
		types = append(types, "forwarded-streamlocal@openssh.com")
	}
	for _, kind := range types {
		opens := client.HandleChannelOpen(kind)
		if opens == nil {
			f.Close()
			return nil, errors.New("the connection has its forwards already")
		}
		f.work.Go(func() { f.answer(opens) })
	}
	var failures []error
	for _, remote := range []bool{false, true} {
		for _, rule := range rules {
			if rule.remote() != remote {
				continue
			}
			start := f.listen
			if remote {
				start = f.ask
			}
			if err := start(rule); err != nil {
				failures = append(failures, err)
			}
		}
		if len(failures) > 0 && conf.Yes("exitonforwardfailure") {
			f.Close()
			return nil, errors.Join(failures...)
		}
	}
	for _, failure := range failures {
		f.logf("Warning: %v", failure)
	}
	return f, nil
}

// Bound are the forwards that are open. A remote one with port 0 has the port the host gave it.
func (f *Forwards) Bound() []Rule {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.bound)
}

// Close ends every forward and its connections. A host that does not answer keeps what waits for it until the
// connection is over.
func (f *Forwards) Close() {
	f.closing.Do(func() {
		f.end()
		// The channels the host opens before it hears of the end still need an answer.
		settle(func() {
			f.takeBack()
			close(f.quit)
			f.work.Wait()
		})
	})
}

// settle waits for the end of work that can wait for the host itself, and gives up after closeWait.
func settle(work func()) {
	over := make(chan struct{})
	go func() {
		work()
		close(over)
	}()
	select {
	case <-over:
	case <-time.After(closeWait):
	}
}

// dial connects to a target on this side.
func (f *Forwards) dial(host string, port int) (net.Conn, error) {
	return names.Dial(f.ctx, dialer(f.conf), f.conf.Network(), host, strconv.Itoa(port))
}

// dialer has the time limit of the config.
func dialer(conf *sshconf.Config) *net.Dialer {
	limit, err := sshconf.Seconds(conf.Value("connecttimeout"))
	if err != nil {
		limit = 0
	}
	return &net.Dialer{Timeout: time.Duration(limit) * time.Second}
}

// origin is where a connection comes from. A socket with no address gets the
// ssh makes up.
func origin(conn net.Conn) (host string, port uint32) {
	if from, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		return from.IP.String(), uint32(from.Port)
	}
	return "127.0.0.1", 65535
}

// failed is an error of a rule, in the words of ssh.
func failed(side string, rule Rule, err error) error {
	where := "listen path " + rule.ListenPath
	if rule.ListenPath == "" {
		where = "listen port " + strconv.Itoa(rule.ListenPort)
	}
	return fmt.Errorf("%s port forwarding failed for %s: %w", side, where, err)
}
