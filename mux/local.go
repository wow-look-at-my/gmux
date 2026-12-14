// local.go holds the local backend: a program on a terminal of this machine.

package mux

import (
	"errors"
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

	// gate guards the fields under it. idle tells of a change to delivering or reading.
	gate sync.Mutex
	idle *sync.Cond
	// frozen is set while the output is kept in late and not sent to the sink.
	frozen bool
	late   []byte
	// delivering is set while the reader is in a call of the sink, and reading while the reader runs.
	delivering, reading bool

	// jobMu guards seen.
	jobMu sync.Mutex
	seen  jobCache
}

// startLocal starts a program on a new terminal, and sends its output to sink.
func startLocal(cmd pty.Command, sink Sink) (*localBackend, error) {
	started, err := pty.Start(cmd)
	if err != nil {
		return nil, err
	}
	b := &localBackend{pty: started, sink: sink, done: make(chan struct{}), cols: cmd.Cols, rows: cmd.Rows}
	b.start()
	return b, nil
}

// adoptLocal takes a terminal that is already open and the program on it, which a server that this process was
// before started. Output reaches sink from the first read on.
func adoptLocal(fd uintptr, pid int, sink Sink) (*localBackend, error) {
	adopted, err := pty.Adopt(fd, pid)
	if err != nil {
		return nil, err
	}
	b := &localBackend{pty: adopted, sink: sink, done: make(chan struct{})}
	b.cols, b.rows = adopted.Size()
	b.start()
	return b, nil
}

// start runs the goroutines of a backend: the one that closes the terminal after the program, and the reader.
func (b *localBackend) start() {
	b.idle = sync.NewCond(&b.gate)
	go func() {
		<-b.pty.Done()
		// Output written before the exit is still in the terminal. Closing ends the read.
		time.Sleep(drainGrace)
		b.pty.Close()
	}()
	b.reading = true
	go b.read()
}

// read sends the program's output to the sink until the terminal closes. While the backend is frozen it keeps
// the output, and it stops when the freeze interrupts it.
func (b *localBackend) read() {
	buf := make([]byte, 64<<10)
	for {
		n, err := b.pty.Read(buf)
		b.gate.Lock()
		if b.frozen {
			b.late = append(b.late, buf[:n]...)
			if err != nil {
				b.reading = false
				b.idle.Broadcast()
				b.gate.Unlock()
				return
			}
			b.gate.Unlock()
			continue
		}
		// The sink is called with no lock held, so the freeze waits for this call through delivering.
		b.delivering = true
		b.gate.Unlock()
		if n > 0 {
			b.sink.Output(buf[:n])
		}
		b.gate.Lock()
		b.delivering = false
		b.idle.Broadcast()
		b.gate.Unlock()
		if err != nil && !errors.Is(err, pty.ErrInterrupted) {
			break
		}
	}
	<-b.pty.Done()
	b.pty.Close()
	close(b.done)
}

// freezeWait is how long a freeze waits for a reader to stop, on a host that cannot interrupt a read.
const freezeWait = 200 * time.Millisecond

// freeze stops the output from reaching the sink: the screen then stays as a copy of it says. The output that
// comes after is kept. It reports a copy of the terminal that stays open across an exec.
func (b *localBackend) freeze() (fd int, err error) {
	if fd, err = b.pty.Inherit(); err != nil {
		return -1, err
	}
	b.gate.Lock()
	b.frozen = true
	for b.delivering {
		b.idle.Wait()
	}
	b.gate.Unlock()
	b.pty.Interrupt(true)
	// The reader stops where the host interrupts it. Where it cannot, it keeps what it reads until the exec.
	stopped := make(chan struct{})
	go func() {
		b.gate.Lock()
		for b.reading {
			b.idle.Wait()
		}
		b.gate.Unlock()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(freezeWait):
	}
	return fd, nil
}

// kept is the output that came while the backend was frozen.
func (b *localBackend) kept() []byte {
	b.gate.Lock()
	defer b.gate.Unlock()
	return append([]byte(nil), b.late...)
}

// thaw undoes a freeze: the kept output reaches the sink, and the reader reads on.
func (b *localBackend) thaw() {
	b.pty.Interrupt(false)
	b.gate.Lock()
	late := b.late
	b.late, b.frozen = nil, false
	restart := !b.reading
	b.reading = true
	b.gate.Unlock()
	if len(late) > 0 {
		b.sink.Output(late)
	}
	if restart {
		go b.read()
	}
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

// Pid is the process the pane started.
func (b *localBackend) Pid() int { return b.pty.Pid() }

func (b *localBackend) Host() string { return "" }

func (b *localBackend) Key() string { return "" }

func (b *localBackend) Answers() bool { return true }
