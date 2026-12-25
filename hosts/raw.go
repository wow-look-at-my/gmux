// raw.go holds the carrier of a program on a host that keeps none. The program runs on the terminal of a connection
// of its own, and ends with that connection.

package hosts

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/pty"
)

// rawDrain is how long the terminal of a connection that ended is still read.
const rawDrain = 200 * time.Millisecond

// sshFailed is the status ssh ends with when the connection failed, and not the program.
const sshFailed = 255

// raw is the carrier of a program that runs on the terminal of its connection.
type raw struct {
	r *remote
	// mu guards the carrier, which start sets: gmux's own ssh, or the terminal of a program of this machine.
	mu     sync.Mutex
	native *link.Program
	pty    *pty.Pty
}

func newRaw(r *remote) *raw { return &raw{r: r} }

// term is the terminal of the connection, once start made it.
func (w *raw) term() *pty.Pty {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.pty
}

// start runs the transport on a terminal of this machine, with the program as its remote command. An ssh host
// gives the program a terminal of its own, and ssh asks its questions in the pane.
func (w *raw) start() {
	r := w.r
	r.mu.Lock()
	cols, rows := r.cols, r.rows
	queued := r.queued
	r.queued = nil
	r.mu.Unlock()
	env := spawnEnv(r.spawn.Env)
	line := rawLine(r.spawn.Dir, env, r.spawn.Command)
	native := r.h.cfg.Transport().Native
	if native == nil {
		w.outside(line, env, cols, rows, queued)
		return
	}
	program, ctx := link.NewProgram(terminalName(env), cols, rows, r.sink.Output)
	w.mu.Lock()
	w.native = program
	w.mu.Unlock()
	w.begun(cols, rows)
	if len(queued) > 0 {
		program.Queue(queued)
	}
	go func() {
		status, err := program.Run(ctx, native, line)
		if errors.Is(err, link.ErrProgram) {
			w.mu.Lock()
			w.native = nil
			w.mu.Unlock()
			w.outside(line, env, cols, rows, queued)
			return
		}
		why := ""
		if err != nil {
			why = err.Error()
		}
		w.over(status, why)
	}()
}

// begun marks the program as started. The pane's own screen answers the program from here on.
func (w *raw) begun(cols, rows int) {
	w.r.mu.Lock()
	w.r.started = true
	w.r.mu.Unlock()
	w.r.sink.Replace(mux.Snapshot{Cols: cols, Rows: rows})
}

// outside runs the transport as a program of this machine, on a terminal of its own.
func (w *raw) outside(line, env []string, cols, rows int, queued []byte) {
	r := w.r
	argv := r.h.cfg.Transport().Terminal(line)
	if len(argv) == 0 {
		r.finish(-1, "no command reaches "+r.h.cfg.Name)
		return
	}
	started, err := pty.Start(pty.Command{Path: argv[0], Args: argv[1:], Env: localEnv(env), Cols: cols, Rows: rows})
	if err != nil {
		r.finish(-1, err.Error())
		return
	}
	w.mu.Lock()
	w.pty = started
	w.mu.Unlock()
	w.begun(cols, rows)
	if len(queued) > 0 {
		_, _ = started.Write(queued)
	}
	go func() {
		<-started.Done()
		// Output written before the exit is still in the terminal. Closing ends the read.
		time.Sleep(rawDrain)
		started.Close()
	}()
	go w.read()
}

// terminalName is the TERM of an environment, or empty.
func terminalName(env []string) string {
	term := ""
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "TERM="); ok {
			term = value
		}
	}
	return term
}

// localEnv is the environment of the transport: this server's, with the name of the pane's terminal. ssh gives
// that name to the host.
func localEnv(spawn []string) []string {
	term := terminalName(spawn)
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if term == "" || !strings.HasPrefix(entry, "TERM=") {
			env = append(env, entry)
		}
	}
	if term != "" {
		env = append(env, "TERM="+term)
	}
	return env
}

// read gives the pane the output of the terminal until it closes, then ends the program.
func (w *raw) read() {
	term := w.term()
	buf := make([]byte, 64<<10)
	for {
		n, err := term.Read(buf)
		if n > 0 {
			w.r.sink.Output(buf[:n])
		}
		if err != nil && !errors.Is(err, pty.ErrInterrupted) {
			break
		}
	}
	<-term.Done()
	term.Close()
	w.over(term.ExitCode(), "")
}

// over ends the program with its status. A status with no reason can be that of the connection.
func (w *raw) over(status int, why string) {
	if why == "" && status == sshFailed && w.r.h.cfg.Transport().Kind == "ssh" {
		why = "the connection to " + w.r.h.cfg.Name + " ended, and the program with it"
	}
	w.r.finish(status, why)
}

// own is the program over gmux's own ssh, or nil.
func (w *raw) own() *link.Program {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.native
}

func (w *raw) write(b []byte) error {
	if program := w.own(); program != nil {
		_, err := program.Write(b)
		return err
	}
	term := w.term()
	if term == nil {
		return nil
	}
	_, err := term.Write(b)
	return err
}

func (w *raw) resize(cols, rows int) {
	if program := w.own(); program != nil {
		_ = program.Resize(cols, rows)
		return
	}
	if term := w.term(); term != nil {
		_ = term.Resize(cols, rows, 0, 0)
	}
}

// end hangs the terminal up, which ends the connection and the program.
func (w *raw) end() {
	if program := w.own(); program != nil {
		program.Close()
		return
	}
	term := w.term()
	if term == nil {
		return
	}
	term.Close()
	time.AfterFunc(time.Second, func() {
		select {
		case <-term.Done():
		default:
			term.Kill()
		}
	})
}

// stop ends the connection: nothing keeps the program without it.
func (w *raw) stop() { w.end() }

// process reads what the terminal runs in its foreground, which is the transport.
func (w *raw) process() mux.Process {
	if w.own() != nil {
		return mux.Process{Name: "ssh"}
	}
	term := w.term()
	if term == nil {
		return mux.Process{}
	}
	pgrp, err := term.Foreground()
	if err != nil {
		return mux.Process{}
	}
	described, err := pty.Describe(pgrp)
	if err != nil {
		return mux.Process{}
	}
	return mux.Process{Name: described.Name, Dir: described.Dir, Job: pgrp != term.Pid()}
}

// info is a link that is up: the terminal of the connection is the pane's.
func (w *raw) info(keeper mux.LinkInfo) mux.LinkInfo {
	return mux.LinkInfo{Host: keeper.Host, State: mux.LinkUp, Since: keeper.Since}
}

func (w *raw) listed(keptEntry, bool) {}

func (w *raw) connect() {}

func (w *raw) disconnect() {}

// lost does nothing. The program has a connection of its own, and only that connection says when it is over.
func (w *raw) lost() {}
