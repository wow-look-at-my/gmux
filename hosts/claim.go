// claim.go holds what a connection to a tmux does once it answered. It finds the programs of this server again, and
// reads the panes of the host every second.

package hosts

import (
	"io"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// found is a window of this server that a connection found on the host.
type found struct {
	window, pane string
	cols, rows   int
}

// claim matches the windows on the host with the programs this server keeps there. A program finds its window
// again by its tag. A started program whose window is gone ended while the host was out of reach. A program that
// has not started yet starts now.
func (h *host) claim(c *tmuxctl.Client, session string, lines []string) {
	owned := map[string]found{}
	prefix := h.m.o.Owner + "/"
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) != 5 {
			continue
		}
		key, ok := strings.CutPrefix(fields[2], prefix)
		if !ok {
			continue
		}
		cols, _ := strconv.Atoi(fields[3])
		rows, _ := strconv.Atoi(fields[4])
		owned[key] = found{window: fields[0], pane: fields[1], cols: cols, rows: rows}
	}
	h.mu.Lock()
	remotes := append([]*remote(nil), h.remotes...)
	kills := h.kills
	h.kills = nil
	h.mu.Unlock()

	for _, key := range kills {
		if f, ok := owned[key]; ok {
			_ = c.Send(nil, tmuxctl.Cmd{"kill-window", "-t", f.window})
			delete(owned, key)
		}
	}
	var fresh []*remote
	for _, r := range remotes {
		if r.carried() != nil {
			// The program started while the host had no tmux, and runs outside it.
			continue
		}
		if f, ok := owned[r.key]; ok {
			r.rebind(c, f.window, f.pane, f.cols, f.rows)
			delete(owned, r.key)
			continue
		}
		r.mu.Lock()
		started := r.started
		r.starting = false
		r.mu.Unlock()
		if started {
			r.finish(-1, "the program ended while its host was out of reach")
			continue
		}
		fresh = append(fresh, r)
	}
	h.settle(c, owned)
	h.poke()
	h.carry()
	for _, r := range fresh {
		r.start(c, session)
	}
	go h.beat(c, session)
	// A connection that only had ends of programs to deliver leaves nothing to keep.
	h.retireIfIdle()
}

// listening notes when a connection last read a byte from its host.
type listening struct {
	r  io.Reader
	at *atomic.Int64
}

func (l listening) Read(b []byte) (int, error) {
	n, err := l.r.Read(b)
	if n > 0 {
		l.at.Store(int64(sinceStart()))
	}
	return n, err
}

// processStart is when this process started. A time since then does not jump with the clock of the machine.
var processStart = time.Now()

// sinceStart is how long this process runs.
func sinceStart() time.Duration { return time.Since(processStart) }

// lastHeard is when a byte last came from the host, as a time since the start of this process.
// A mirror on a channel hears with the connection that carries it.
func (h *host) lastHeard() time.Duration {
	at := h.heard.Load()
	h.mu.Lock()
	k, riding := h.carrier, h.riding != nil
	h.mu.Unlock()
	if riding && k != nil {
		at = max(at, k.heard.Load())
	}
	return time.Duration(at)
}

// beat reads the host's panes every second: what each program runs and where, and which have died. A connection
// whose host sends nothing for the beat limit ends, and the link starts it again.
func (h *host) beat(c *tmuxctl.Client, session string) {
	ticker := time.NewTicker(beatCheck)
	defer ticker.Stop()
	began := sinceStart()
	var asked time.Time
	for {
		select {
		case <-ticker.C:
		case <-h.stop:
			return
		}
		if h.current() != c {
			return
		}
		// Any byte from the host proves the connection, so a host that sends much output is not silent.
		if sinceStart()-max(h.lastHeard(), began) > h.m.o.BeatLimit {
			h.fail(c, errDrop)
			return
		}
		if time.Since(asked) < beat {
			continue
		}
		asked = time.Now()
		_ = c.Send(func(r []tmuxctl.Result) {
			if !r[0].Err {
				h.panes(c, r[0].Lines)
			}
		}, tmuxctl.Cmd{"list-panes", "-s", "-t", session, "-F", paneFormat})
	}
}

// panes takes what tmux said about each pane.
func (h *host) panes(c *tmuxctl.Client, lines []string) {
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) != 5 {
			continue
		}
		number, ok := tmuxctl.PaneID(fields[0])
		if !ok {
			continue
		}
		r := h.byNumber(number)
		if r == nil {
			continue
		}
		r.mu.Lock()
		r.process = mux.Process{Name: fields[1], Dir: fields[2]}
		window := r.window
		r.mu.Unlock()
		if fields[3] == "1" && h.mirror == nil {
			// A dead pane stays only where something set remain-on-exit, so this side ends it.
			status, _ := strconv.Atoi(fields[4])
			_ = c.Send(nil, tmuxctl.Cmd{"kill-window", "-t", window})
			r.finish(status, "")
		}
	}
}
