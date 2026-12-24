// x11.go lets programs on the host use the X display here. The host sees a cookie that is good for nothing else.

package forward

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/sshc/wire"

	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// X11 is the X display of this machine for the programs of one connection.
type X11 struct {
	logf    func(format string, args ...any)
	conf    *sshconf.Config
	display display
	real    cookie
	// fake is what the host has in place of the real cookie, with the same length.
	fake []byte
	// until is when an untrusted display takes no more connections. Zero is never.
	until time.Time
}

// NewX11 finds the display and its cookie, and takes the X connections of the host until the connection ends. A
// connection takes one.
func NewX11(client *wire.Client, conf *sshconf.Config, display string, o Options) (*X11, error) {
	d, err := readDisplay(display)
	if err != nil {
		return nil, err
	}
	x := &X11{logf: o.logf, conf: conf, display: d}
	if err := x.authorize(); err != nil {
		return nil, err
	}
	x.fake = make([]byte, len(x.real.data))
	if _, err := rand.Read(x.fake); err != nil {
		return nil, err
	}
	opens := client.HandleChannelOpen("x11")
	if opens == nil {
		return nil, errors.New("the connection has its X11 forwarding already")
	}
	go x.serve(opens)
	return x, nil
}

// authorize finds the real cookie.
func (x *X11) authorize() error {
	ctx := context.Background()
	name := x.display.name
	// xauth files the display of a forwarded session under the machine, not under localhost.
	if number, ok := strings.CutPrefix(name, "localhost:"); ok {
		name = "unix:" + number
	}
	var err error
	if x.conf.Yes("forwardx11trusted") {
		if x.real, err = trusted(ctx, x.conf, name); err == nil {
			return nil
		}
		// A server that asks for no cookie takes this, and another refuses it.
		x.logf("Warning: No xauth data (%v); using fake authentication data for X11 forwarding.", err)
		x.real = cookie{magicCookie, make([]byte, 16)}
		_, err = rand.Read(x.real.data)
		return err
	}
	text := x.conf.Value("forwardx11timeout")
	if strings.EqualFold(text, "none") {
		// ssh reads this as no value, and that is its default.
		text = "1200"
	}
	limit, err := sshconf.Seconds(text)
	if err != nil {
		return fmt.Errorf("forwardx11timeout: %w", err)
	}
	if limit > 0 {
		x.until = time.Now().Add(time.Duration(limit+1) * time.Second)
	}
	if x.real, err = untrusted(ctx, x.conf, name, limit); err != nil {
		return fmt.Errorf("untrusted X11 forwarding setup failed: %w", err)
	}
	return nil
}

// ErrRefused is the answer of a host that forwards no X11. A program runs there all the same.
var ErrRefused = errors.New("the host refused X11 forwarding")

// Request asks the host for X11 forwarding on a session, before its program starts.
func (x *X11) Request(session wire.Channel) error {
	ok, err := session.SendRequest("x11-req", true, wire.Marshal(struct {
		Single   bool
		Protocol string
		Cookie   string
		Screen   uint32
	}{false, x.real.protocol, hex.EncodeToString(x.fake), x.display.screen}))
	if err != nil {
		return err
	}
	if !ok {
		return ErrRefused
	}
	return nil
}

func (x *X11) serve(opens <-chan wire.NewChannel) {
	ctx, end := context.WithCancel(context.Background())
	defer end()
	for open := range opens {
		go x.connect(ctx, open)
	}
}

func (x *X11) expired() bool {
	if x.until.IsZero() || time.Now().Before(x.until) {
		return false
	}
	x.logf("Rejected X11 connection after ForwardX11Timeout expired")
	return true
}

// connect carries one X connection of the host.
func (x *X11) connect(ctx context.Context, open wire.NewChannel) {
	if x.expired() {
		_ = open.Reject(wire.Prohibited, "open failed")
		return
	}
	conn, err := x.display.dial(ctx, x.conf)
	if err != nil {
		x.logf("connect to display %s failed: %v", x.display.name, err)
		_ = open.Reject(wire.Prohibited, "open failed")
		return
	}
	defer conn.Close()
	channel, requests, err := open.Accept()
	if err != nil {
		return
	}
	setup, err := x.swap(channel)
	if err == nil {
		_, err = conn.Write(setup)
	}
	if err != nil {
		if !errors.Is(err, io.EOF) {
			x.logf("X11 connection rejected: %v", err)
		}
		channel.Close()
		refuse(requests)
		return
	}
	join(ctx, conn, conn, far{channel, channel, requests})
}

// swap reads the first message of an X client and puts the real cookie in place of the fake one.
func (x *X11) swap(in io.Reader) ([]byte, error) {
	setup := make([]byte, 12)
	if _, err := io.ReadFull(in, setup); err != nil {
		return nil, err
	}
	var order binary.ByteOrder
	switch setup[0] {
	case 'B':
		order = binary.BigEndian
	case 'l':
		order = binary.LittleEndian
	default:
		return nil, fmt.Errorf("its first byte is %#x", setup[0])
	}
	protocol, data := int(order.Uint16(setup[6:])), int(order.Uint16(setup[8:]))
	// Each field fills up to a multiple of a word.
	at := 12 + (protocol+3)&^3
	setup = append(setup, make([]byte, at+(data+3)&^3-12)...)
	if _, err := io.ReadFull(in, setup[12:]); err != nil {
		return nil, err
	}
	if x.expired() {
		return nil, io.EOF
	}
	if string(setup[12:12+protocol]) != x.real.protocol || subtle.ConstantTimeCompare(setup[at:at+data], x.fake) != 1 {
		return nil, errors.New("wrong authentication")
	}
	copy(setup[at:], x.real.data)
	return setup, nil
}
