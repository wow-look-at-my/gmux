// program.go runs a program of a pane on a connection of its own, over gmux's own ssh.

package link

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/wow-look-at-my/go-tmux/sshc"
)

// ErrProgram is why gmux's own ssh does not reach a host: its config needs the ssh program.
var ErrProgram = errProgram

// Program is a program on a host, on the terminal of a connection that ends with it.
type Program struct {
	console *asker
	cancel  context.CancelFunc
	// stdin feeds the program, and input is the other end.
	stdin *io.PipeReader
	input *io.PipeWriter

	mu      sync.Mutex
	session *sshc.Session
	size    sshc.Terminal
}

// NewProgram makes a program that has the size and the name of a terminal. Run starts it. output gets all that
// shows on its terminal, the questions of the sign-in with it.
func NewProgram(term string, cols, rows int, output func([]byte)) (*Program, context.Context) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &Program{
		cancel: cancel, size: sshc.Terminal{Name: term, Cols: cols, Rows: rows},
	}
	p.console = newAsker(output, output, cancel)
	p.stdin, p.input = io.Pipe()
	return p, ctx
}

// Run signs in to the host and runs the command until it is over. It returns the status of the program. An error is
// why the program never ran, and ErrProgram when the ssh program has to run it.
func (p *Program) Run(ctx context.Context, n *Native, command []string) (status int, err error) {
	defer p.Close()
	conn, err := n.open(ctx, p.console, false, false, 0)
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("the sign-in was stopped")
		}
		return -1, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, conn.Close)()
	output := writer(p.console.say)
	p.mu.Lock()
	size := p.size
	s, err := conn.Start(remoteLine(command), p.stdin, output, output, &size)
	p.session = s
	p.mu.Unlock()
	if err != nil {
		return -1, err
	}
	return s.Wait(), nil
}

// writer is a function as an io.Writer.
type writer func([]byte)

func (w writer) Write(b []byte) (int, error) {
	w(b)
	return len(b), nil
}

// Queue is input for the program, which gets it once it runs. No question of the sign-in takes it for an answer.
func (p *Program) Queue(b []byte) {
	go func() { _, _ = p.input.Write(b) }()
}

// Write types into the terminal: an answer while the sign-in asks, and input of the program after that.
func (p *Program) Write(b []byte) (int, error) {
	p.mu.Lock()
	runs := p.session != nil
	p.mu.Unlock()
	if !runs {
		p.console.input(b)
		return len(b), nil
	}
	return p.input.Write(b)
}

// Resize tells the program the size of its terminal.
func (p *Program) Resize(cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.size.Cols, p.size.Rows = cols, rows
	if p.session == nil {
		return nil
	}
	return p.session.Resize(cols, rows)
}

// Close ends the connection, and the program with it.
func (p *Program) Close() {
	p.cancel()
	p.stdin.Close()
}
