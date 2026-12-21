// client.go holds the client: one control-mode connection to a tmux server.

// Package tmuxctl speaks tmux's control mode: the commands gmux sends, and the answers and notifications tmux
// writes back.
package tmuxctl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

// Result is tmux's answer to one command.
type Result struct {
	Lines []string
	// Err is set when the command failed. Lines then hold tmux's message.
	Err bool
}

// Error is the message of a failed command.
func (r Result) Error() string { return strings.Join(r.Lines, "; ") }

// Notifier receives what tmux writes outside an answer. Its methods run on the reader goroutine and must not
// block.
type Notifier interface {
	// Output is output of a pane, already unescaped.
	Output(pane int, data []byte)
	// Notify is any other notification: its name without the percent sign, and the rest of its line.
	Notify(name, rest string)
}

// ErrClosed is the error of an answer the connection ended before.
var ErrClosed = errors.New("the connection to tmux ended")

// call waits for the answers to one line of commands.
type call struct {
	results []Result
	want    int
	done    func([]Result)
	// pack is set on the call whose answer starts the packed stream.
	pack bool
}

// Client is one control-mode connection. Send queues commands from any goroutine and never waits for the network.
type Client struct {
	notify Notifier
	// channel is set on the client of a channel of a packed stream.
	channel bool

	mu      sync.Mutex
	queue   []byte
	waiting []*call
	ended   bool
	signal  chan struct{}
}

// New returns a client that reports notifications to n.
func New(n Notifier) *Client {
	return &Client{notify: n, signal: make(chan struct{}, 1)}
}

// NewChannel returns the client of a channel of a packed stream.
func NewChannel(n Notifier) *Client {
	c := New(n)
	c.channel = true
	return c
}

// Raw queues whole lines that no answer comes back for on this client: the command lines of a channel.
func (c *Client) Raw(lines []byte) {
	c.mu.Lock()
	if !c.ended {
		c.queue = append(c.queue, lines...)
	}
	c.mu.Unlock()
	select {
	case c.signal <- struct{}{}:
	default:
	}
}

// Send queues one line of commands. done receives one result per command, on
// the reader goroutine.
func (c *Client) Send(done func([]Result), cmds ...Cmd) error {
	return c.send(done, false, cmds...)
}

// Pack asks a gmux host to compress what it writes. done hears whether the
// host does.
func (c *Client) Pack(done func(ok bool)) error {
	return c.send(func(r []Result) { done(!r[0].Err) }, true, PackCmd())
}

func (c *Client) send(done func([]Result), pack bool, cmds ...Cmd) error {
	if len(cmds) == 0 {
		return errors.New("no command to send")
	}
	var line strings.Builder
	for i, cmd := range cmds {
		if i > 0 {
			line.WriteString(" ; ")
		}
		text, err := cmd.line()
		if err != nil {
			return err
		}
		line.WriteString(text)
	}
	line.WriteByte('\n')
	cl := &call{want: len(cmds), done: done, pack: pack}
	c.mu.Lock()
	if c.ended {
		c.mu.Unlock()
		cl.fail()
		return nil
	}
	c.queue = append(c.queue, line.String()...)
	c.waiting = append(c.waiting, cl)
	c.mu.Unlock()
	select {
	case c.signal <- struct{}{}:
	default:
	}
	return nil
}

// fail answers every command of the call with ErrClosed.
func (cl *call) fail() {
	for len(cl.results) < cl.want {
		cl.results = append(cl.results, Result{Lines: []string{ErrClosed.Error()}, Err: true})
	}
	if cl.done != nil {
		cl.done(cl.results)
	}
}

// Run speaks the protocol until in ends, tmux says it exits, or ctx is done. in is tmux's output and out its
// input. up is called once tmux's first answer is whole. A tmux that ends before that gives its reason as the
// error. Commands still waiting when Run returns fail.
func (c *Client) Run(ctx context.Context, in io.Reader, out io.Writer, up func()) error {
	stop := make(chan struct{})
	writeErr := make(chan error, 1)
	go func() { writeErr <- c.write(out, stop) }()
	readErr := make(chan error, 1)
	go func() { readErr <- c.read(in, up) }()
	var err error
	select {
	case err = <-readErr:
	case err = <-writeErr:
	case <-ctx.Done():
		err = ctx.Err()
	}
	close(stop)
	c.end()
	return err
}

// end fails every waiting command, and every command sent later.
func (c *Client) end() {
	c.mu.Lock()
	c.ended = true
	waiting := c.waiting
	c.waiting = nil
	c.queue = nil
	c.mu.Unlock()
	for _, cl := range waiting {
		cl.fail()
	}
}

// write sends queued lines to tmux. It holds no lock while it writes.
func (c *Client) write(out io.Writer, stop <-chan struct{}) error {
	for {
		select {
		case <-c.signal:
		case <-stop:
			return nil
		}
		for {
			c.mu.Lock()
			pending := c.queue
			c.queue = nil
			c.mu.Unlock()
			if len(pending) == 0 {
				break
			}
			if _, err := out.Write(pending); err != nil {
				return err
			}
		}
	}
}

// guard is the header of an answer: %begin, %end and %error carry the same one.
type guard struct {
	time, number, flags string
}

func parseGuard(rest string) (guard, bool) {
	fields := strings.Fields(rest)
	if len(fields) != 3 {
		return guard{}, false
	}
	return guard{fields[0], fields[1], fields[2]}, true
}

// read parses what tmux writes. It returns nil when tmux says it exits or in ends after an answer.
func (c *Client) read(in io.Reader, up func()) error {
	r := bufio.NewReaderSize(in, 64<<10)
	var (
		inBlock bool
		open    guard
		lines   []string
		said    bool
		// packed is set once the host compresses what it writes.
		packed = c.channel
		// stray is the last line that came before tmux's first answer and is not the protocol.
		stray string
	)
	for {
		raw, err := r.ReadString('\n')
		if raw == "" && err != nil {
			if !errors.Is(err, io.EOF) {
				return err
			}
			if !said && stray != "" {
				// A command that never spoke the protocol may have said why on its output.
				return fmt.Errorf("tmux did not start: %s", stray)
			}
			return nil
		}
		line := strings.TrimSuffix(strings.TrimSuffix(raw, "\n"), "\r")
		// byLength is set for a line that came by its length. It is never the end of an answer.
		byLength := false
		if size, ok := strings.CutPrefix(line, binMark); ok && packed {
			if line, err = readBin(r, size); err != nil {
				return err
			}
			byLength = true
		}
		if inBlock {
			if g, ok := closing(line); ok && g == open && !byLength {
				inBlock = false
				failed := strings.HasPrefix(line, "%error ")
				if open.flags == "1" {
					pack, perr := c.answer(Result{Lines: lines, Err: failed})
					if perr != nil {
						return perr
					}
					if pack {
						// The host compresses all it writes after this answer.
						unpacker, uerr := newUnpacker(r)
						if uerr != nil {
							return uerr
						}
						defer unpacker.Close()
						r, packed = bufio.NewReaderSize(unpacker, 64<<10), true
					}
				} else if failed && !said {
					// tmux refused the command it was started with, and exits.
					return fmt.Errorf("tmux refused to start: %s", strings.Join(lines, " "))
				}
				if !said && up != nil {
					up()
				}
				said = true
				lines = nil
				continue
			}
			lines = append(lines, line)
			continue
		}
		name, rest, isNote := strings.Cut(line, " ")
		if !strings.HasPrefix(name, "%") {
			// The host may print text before tmux starts, from a login script. It is not the protocol.
			if !said && strings.TrimSpace(line) != "" {
				stray = strings.TrimSpace(line)
			}
			continue
		}
		name = name[1:]
		if !isNote {
			rest = ""
		}
		switch name {
		case "begin":
			g, ok := parseGuard(rest)
			if !ok {
				return fmt.Errorf("tmux wrote a malformed answer header: %q", line)
			}
			inBlock, open, lines = true, g, nil
		case "output":
			pane, data, ok := parseOutput(rest, false)
			if !ok {
				return fmt.Errorf("tmux wrote malformed output: %.80q", line)
			}
			c.notify.Output(pane, data)
		case "data":
			pane, data, ok := parseData(rest)
			if !ok || !packed {
				return fmt.Errorf("tmux wrote malformed output: %.80q", line)
			}
			c.notify.Output(pane, data)
		case "extended-output":
			pane, data, ok := parseOutput(rest, true)
			if !ok {
				return fmt.Errorf("tmux wrote malformed output: %.80q", line)
			}
			c.notify.Output(pane, data)
		case "exit":
			c.notify.Notify(name, rest)
			if !said && rest != "" {
				// tmux gives its reason on this line when it exits before any answer.
				return fmt.Errorf("tmux exited: %s", rest)
			}
			return nil
		default:
			c.notify.Notify(name, rest)
		}
	}
}

// closing reports whether a line ends an answer, and its guard.
func closing(line string) (guard, bool) {
	rest, ok := strings.CutPrefix(line, "%end ")
	if !ok {
		rest, ok = strings.CutPrefix(line, "%error ")
	}
	if !ok {
		return guard{}, false
	}
	return parseGuard(rest)
}

// skipped is the result of a command tmux did not run.
var skipped = Result{Lines: []string{"tmux did not run this command: an earlier one on its line failed"}, Err: true}

// answer gives one result to the oldest waiting line of commands. A failed command ends its line: tmux runs none
// of the commands after it and answers none of them.
func (c *Client) answer(r Result) (pack bool, err error) {
	c.mu.Lock()
	if len(c.waiting) == 0 {
		c.mu.Unlock()
		return false, errors.New("tmux answered a command nobody sent")
	}
	cl := c.waiting[0]
	cl.results = append(cl.results, r)
	for r.Err && len(cl.results) < cl.want {
		cl.results = append(cl.results, skipped)
	}
	complete := len(cl.results) == cl.want
	if complete {
		c.waiting = c.waiting[1:]
	}
	c.mu.Unlock()
	if complete && cl.done != nil {
		cl.done(cl.results)
	}
	return complete && cl.pack && !r.Err, nil
}

// parseOutput reads the pane and the data of an output notification. Extended output carries an age and more
// fields before a colon.
func parseOutput(rest string, extended bool) (pane int, data []byte, ok bool) {
	id, rest, _ := strings.Cut(rest, " ")
	pane, ok = PaneID(id)
	if !ok {
		return 0, nil, false
	}
	if extended {
		_, value, found := strings.Cut(rest, " : ")
		if !found {
			// A notification with no data ends with the colon.
			if !strings.HasSuffix(rest, " :") {
				return 0, nil, false
			}
			value = ""
		}
		rest = value
	}
	return pane, Unescape(nil, rest), true
}

// PaneID reads a pane id: a percent sign and a number.
func PaneID(s string) (int, bool) {
	return prefixed(s, '%')
}

// WindowID reads a window id: an at sign and a number.
func WindowID(s string) (int, bool) {
	return prefixed(s, '@')
}

// SessionID reads a session id: a dollar sign and a number.
func SessionID(s string) (int, bool) {
	return prefixed(s, '$')
}

func prefixed(s string, mark byte) (int, bool) {
	if len(s) < 2 || s[0] != mark {
		return 0, false
	}
	n, err := strconv.Atoi(s[1:])
	return n, err == nil && n >= 0
}

// Unescape appends the bytes of control-mode output to dst. tmux writes a byte below a space, and a backslash,
// as a backslash and octal digits.
func Unescape(dst []byte, s string) []byte {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) && octal(s[i+1]) && octal(s[i+2]) && octal(s[i+3]) {
			dst = append(dst, (s[i+1]-'0')<<6|(s[i+2]-'0')<<3|(s[i+3]-'0'))
			i += 3
			continue
		}
		dst = append(dst, s[i])
	}
	return dst
}

func octal(b byte) bool { return b >= '0' && b <= '7' }
