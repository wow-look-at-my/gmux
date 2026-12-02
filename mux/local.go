// local.go holds the local backend: a program on a terminal of this machine.

package mux

import (
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/pty"
)

// localBackend runs a program on a pty.
type localBackend struct {
	pty  *pty.Pty
	sink Sink
	done chan struct{}

	// size guards the size of the terminal: its cells, and the pixels of one cell.
	size                  sync.Mutex
	cols, rows            int
	cellWidth, cellHeight int
}

// startLocal starts a program on a new terminal, and sends its output to sink.
func startLocal(cmd pty.Command, sink Sink) (*localBackend, error) {
	started, err := pty.Start(cmd)
	if err != nil {
		return nil, err
	}
	b := &localBackend{pty: started, sink: sink, done: make(chan struct{}), cols: cmd.Cols, rows: cmd.Rows}
	go b.read()
	return b, nil
}

// read sends the program's output to the sink until the terminal closes.
func (b *localBackend) read() {
	go func() {
		<-b.pty.Done()
		// Output written before the exit is still in the terminal. Closing ends the read below.
		time.Sleep(drainGrace)
		b.pty.Close()
	}()
	buf := make([]byte, 64<<10)
	for {
		n, err := b.pty.Read(buf)
		if n > 0 {
			b.sink.Output(buf[:n])
		}
		if err != nil {
			break
		}
	}
	<-b.pty.Done()
	b.pty.Close()
	close(b.done)
}

func (b *localBackend) Write(p []byte) error {
	_, err := b.pty.Write(p)
	return err
}

func (b *localBackend) Resize(cols, rows int) {
	b.size.Lock()
	defer b.size.Unlock()
	b.cols, b.rows = cols, rows
	_ = b.pty.Resize(cols, rows, cols*b.cellWidth, rows*b.cellHeight)
}

// SetCellSize tells the terminal how many pixels a cell is. A program reads the size of its terminal in pixels
// from there.
func (b *localBackend) SetCellSize(width, height int) {
	b.size.Lock()
	defer b.size.Unlock()
	if width <= 0 || height <= 0 || width == b.cellWidth && height == b.cellHeight {
		return
	}
	b.cellWidth, b.cellHeight = width, height
	_ = b.pty.Resize(b.cols, b.rows, b.cols*width, b.rows*height)
}

// Close hangs the terminal up.
func (b *localBackend) Close() {
	b.pty.Close()
	// A program that ignores the hangup is not allowed to keep a pane the user closed.
	time.AfterFunc(time.Second, func() {
		select {
		case <-b.pty.Done():
		default:
			b.pty.Kill()
		}
	})
}

// Release ends the program: nothing keeps a local one once its terminal goes.
func (b *localBackend) Release() { b.Close() }

func (b *localBackend) Done() <-chan struct{} { return b.done }

func (b *localBackend) Exit() (int, string) { return b.pty.ExitCode(), "" }

// Process reads what the terminal runs in the foreground. A host that cannot say gives nothing.
func (b *localBackend) Process() Process {
	pgrp, err := b.pty.Foreground()
	if err != nil {
		return Process{}
	}
	described, err := pty.Describe(pgrp)
	if err != nil {
		return Process{}
	}
	return Process{Name: described.Name, Dir: described.Dir, Job: pgrp != b.pty.Pid()}
}

func (b *localBackend) Host() string { return "" }

func (b *localBackend) Key() string { return "" }

func (b *localBackend) Answers() bool { return true }
