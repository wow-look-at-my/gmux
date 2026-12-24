// raw.go holds the carrier of a program on a host that keeps none. The program runs on the terminal of a connection
// of its own, and ends with that connection.

package hosts

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"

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
	// mu guards pty, which start sets.
	mu  sync.Mutex
	pty *pty.Pty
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
	argv := r.h.cfg.Transport().Terminal(rawLine(r.spawn.Dir, env, r.spawn.Command))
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
	r.mu.Lock()
	r.started = true
	r.mu.Unlock()
	// The pane's own screen answers the program from here on.
	r.sink.Replace(mux.Snapshot{Cols: cols, Rows: rows})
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

// localEnv is the environment of the transport: this server's, with the name of the pane's terminal. ssh gives
// that name to the host.
func localEnv(spawn []string) []string {
	term := ""
	for _, entry := range spawn {
		if value, ok := strings.CutPrefix(entry, "TERM="); ok {
			term = value
		}
	}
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
	status, why := term.ExitCode(), ""
	if status == sshFailed && w.r.h.cfg.Transport().Kind == "ssh" {
		why = "the connection to " + w.r.h.cfg.Name + " ended, and the program with it"
	}
	w.r.finish(status, why)
}

func (w *raw) write(b []byte) error {
	term := w.term()
	if term == nil {
		return nil
	}
	_, err := term.Write(b)
	return err
}

func (w *raw) resize(cols, rows int) {
	if term := w.term(); term != nil {
		_ = term.Resize(cols, rows, 0, 0)
	}
}

// end hangs the terminal up, which ends the connection and the program.
func (w *raw) end() {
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
