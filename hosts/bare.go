// bare.go holds a host with no gmux and no tmux. Its keeper link carries a few commands. Each program has a
// carrier of its own: a connection to the script that keeps it, or a terminal the program ends with.

package hosts

import (
	"bufio"
	"context"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/mux"
)

const (
	// bareKept is a host that keeps a program with script, and bareRaw a host that keeps none.
	bareKept = "kept"
	bareRaw  = "raw"
	// bareQueue is how many commands to a keeper may wait for the transport to take them.
	bareQueue = 256
)

// carrier runs one program on a host with no gmux and no tmux. No call waits for long.
type carrier interface {
	// start runs the program, or finds it again.
	start()
	write(b []byte) error
	resize(cols, rows int)
	// end ends the program on the host.
	end()
	// stop lets go of what this machine holds for the program.
	stop()
	process() mux.Process
	// info is what the pane shows of the connection to the program. keeper is the state of the host's own link.
	info(keeper mux.LinkInfo) mux.LinkInfo
	// listed takes what the keeper said about the program. found is false for a program it did not list.
	listed(entry keptEntry, found bool)
	// connect starts the connection to the program again after disconnect stopped it.
	connect()
	disconnect()
	// lost says that the keeper's connection stopped answering.
	lost()
}

// keptEntry is what a keeper says about one program the host keeps.
type keptEntry struct {
	// state is run, exit or dead.
	state  string
	status int
	// total is the size of all the output of a program that is over.
	total   int64
	process mux.Process
}

// bareConn is one connection to the keeper of a host with no gmux and no tmux.
type bareConn struct {
	h    *host
	kind string
	// cmds are the commands the transport has not taken yet.
	cmds chan string
	// lists guards the counts of the lists and the channel that says one was answered.
	lists sync.Mutex
	// asked and answered count the lists the keeper was sent and the lists it answered. It answers in order.
	asked, answered int
	// heard is closed, and made anew, each time the keeper answers a list.
	heard chan struct{}
}

// send gives the keeper a command. It never waits: a keeper that takes none for long is one whose connection ends.
func (b *bareConn) send(cmd string) bool {
	select {
	case b.cmds <- cmd:
		return true
	default:
		b.h.logf("%s: the keeper takes no command, so %q is not sent", b.h.cfg.Name, cmd)
		return false
	}
}

// list asks the keeper what it keeps. It answers which list of the connection
// this is, and whether it was sent.
func (b *bareConn) list() (int, bool) {
	b.lists.Lock()
	defer b.lists.Unlock()
	if !b.send("list") {
		return 0, false
	}
	b.asked++
	return b.asked, true
}

// listAnswered counts one answer of the keeper to a list.
func (b *bareConn) listAnswered() {
	b.lists.Lock()
	b.answered++
	close(b.heard)
	b.heard = make(chan struct{})
	b.lists.Unlock()
}

// flush waits up to a deadline for the keeper to take every command sent before, and reports whether it did. The
// keeper answers in order, so the answer to this list means it took all that came before. The answer to a list
// sent earlier says nothing about them.
func (b *bareConn) flush(deadline time.Duration) bool {
	mine, sent := b.list()
	if !sent {
		return false
	}
	late := time.After(deadline)
	for {
		b.lists.Lock()
		done, heard := b.answered >= mine, b.heard
		b.lists.Unlock()
		if done {
			return true
		}
		select {
		case <-heard:
		case <-late:
			b.h.logf("%s: the keeper did not take the last commands within %v", b.h.cfg.Name, deadline)
			return false
		}
	}
}

// bareKind reads the first line of a keeper, when it is the line of a host with no gmux and no tmux.
func bareKind(in *bufio.Reader) (kind, why string, ok bool) {
	if head, err := in.Peek(len(bareMark)); err != nil || string(head) != bareMark {
		return "", "", false
	}
	line, err := in.ReadString('\n')
	if err != nil {
		return "", "", false
	}
	// A host that keeps no program says why after the kind.
	said, why, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, bareMark)), " ")
	if said == bareRaw {
		return bareRaw, why, true
	}
	return bareKept, "", true
}

// runBare speaks to the keeper of a host with no gmux and no tmux until the connection ends.
func (h *host) runBare(ctx context.Context, in *bufio.Reader, out io.Writer, up func(), kind, why string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b := &bareConn{h: h, kind: kind, cmds: make(chan string, bareQueue), heard: make(chan struct{})}
	h.mu.Lock()
	h.client, h.end, h.session, h.packed, h.gmux, h.version = nil, nil, "", false, false, ""
	h.bare, h.kind, h.ready, h.spoke, h.misses = b, kind, true, true, 0
	kills := h.kills
	h.kills = nil
	h.mu.Unlock()
	defer h.droppedBare(b)
	up()
	h.logf("%s: the host has no gmux and no tmux that starts: %s", h.cfg.Name, bareSays(kind, why))
	for _, key := range kills {
		b.send("kill " + key)
	}
	go func() {
		for {
			select {
			case cmd := <-b.cmds:
				if _, err := io.WriteString(out, cmd+"\n"); err != nil {
					cancel()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	lists := make(chan map[string]keptEntry)
	go func() {
		defer cancel()
		entries := map[string]keptEntry{}
		for {
			line, err := in.ReadString('\n')
			if err != nil {
				return
			}
			if line = strings.TrimRight(line, "\r\n"); line != "." {
				if key, entry, ok := parseKept(line); ok {
					entries[key] = entry
				}
				continue
			}
			select {
			case lists <- entries:
			case <-ctx.Done():
				return
			}
			entries = map[string]keptEntry{}
		}
	}()
	h.carryAll(kind)
	h.poke()
	b.list()
	ticker := time.NewTicker(beat)
	defer ticker.Stop()
	answered, first := time.Now(), true
	for {
		select {
		case entries := <-lists:
			answered = time.Now()
			b.listAnswered()
			h.listed(b, entries, first)
			first = false
		case <-ticker.C:
			if time.Since(answered) > h.m.o.BeatLimit {
				h.logf("%s: the keeper stopped answering", h.cfg.Name)
				h.lostBare()
				h.stopMaster()
				return nil
			}
			b.list()
		case <-ctx.Done():
			return nil
		}
	}
}

// bareSays is what a host with no gmux and no tmux does with a program, for a person.
func bareSays(kind, why string) string {
	if kind == bareRaw && why != "" {
		return "a program there ends with its connection, because " + why
	}
	if kind == bareRaw {
		return "a program there ends with its connection"
	}
	return "script keeps the programs there"
}

// parseKept reads one line of a keeper's list. The key, then run and what runs in the foreground, exit with the
// status and the size of the output, or dead.
func parseKept(line string) (string, keptEntry, bool) {
	key, rest, _ := strings.Cut(line, " ")
	state, rest, _ := strings.Cut(rest, " ")
	entry := keptEntry{state: state}
	switch state {
	case "run":
		fields := append(strings.Split(rest, "\t"), "", "", "")
		name := fields[1]
		if slash := strings.LastIndexByte(name, '/'); slash >= 0 {
			name = name[slash+1:]
		}
		entry.process = mux.Process{Name: name, Dir: fields[2], Job: fields[0] == "1"}
	case "exit":
		status, total, _ := strings.Cut(rest, " ")
		entry.status, _ = strconv.Atoi(status)
		entry.total, _ = strconv.ParseInt(total, 10, 64)
	case "dead":
	default:
		return "", keptEntry{}, false
	}
	return key, entry, key != ""
}

// conn is the connection there is now to the keeper of a host with no gmux and no tmux, else nil.
func (h *host) conn() *bareConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.bare
}

// droppedBare forgets a keeper connection that ended.
func (h *host) droppedBare(b *bareConn) {
	h.mu.Lock()
	if h.bare == b {
		h.bare, h.ready, h.orphans = nil, false, nil
	}
	h.mu.Unlock()
	h.poke()
}

// carryAll gives each program of the host that has none a carrier.
func (h *host) carryAll(kind string) {
	h.mu.Lock()
	remotes := append([]*remote(nil), h.remotes...)
	h.mu.Unlock()
	for _, r := range remotes {
		r.carry(kind)
	}
}

// carriers are the carriers of the programs of the host.
func (h *host) carriers() []carrier {
	h.mu.Lock()
	remotes := append([]*remote(nil), h.remotes...)
	h.mu.Unlock()
	var all []carrier
	for _, r := range remotes {
		if c := r.carried(); c != nil {
			all = append(all, c)
		}
	}
	return all
}

// lostBare tells each carrier that the keeper stopped answering.
func (h *host) lostBare() {
	for _, c := range h.carriers() {
		c.lost()
	}
}

// listed takes a keeper's list. Each carrier hears of its program. On the first list of a connection, the kept
// programs of this server that no pane holds are orphans. A program that is over and that nobody holds goes.
func (h *host) listed(b *bareConn, entries map[string]keptEntry, first bool) {
	h.mu.Lock()
	remotes := append([]*remote(nil), h.remotes...)
	h.mu.Unlock()
	held := set.New[string]()
	for _, r := range remotes {
		held.Add(r.key)
		if c := r.carried(); c != nil {
			entry, found := entries[r.key]
			c.listed(entry, found)
		}
	}
	owned := map[string]found{}
	var orphans []mux.Orphan
	for key, entry := range entries {
		switch {
		case held.Contains(key):
		case entry.state != "run":
			b.send("kill " + key)
		case first:
			owned[key] = found{cols: orphanCols, rows: orphanRows}
			orphans = append(orphans, mux.Orphan{Key: key, Cols: orphanCols, Rows: orphanRows})
		}
	}
	if !first {
		return
	}
	h.mu.Lock()
	if h.bare == b {
		h.orphans = owned
	}
	h.mu.Unlock()
	if len(orphans) == 0 {
		h.retireIfIdle()
		return
	}
	h.logf("%s: %d programs of this server have no pane here", h.cfg.Name, len(orphans))
	if h.m.o.Orphans != nil {
		go h.m.o.Orphans(h.cfg.Name, orphans)
	}
}

// orphanCols and orphanRows are the size of a kept program before a pane gives it one.
const orphanCols, orphanRows = 80, 24

// carried is the carrier of a program on a host with no gmux and no tmux, else nil.
func (r *remote) carried() carrier {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.carrier
}

// recarry takes away a carrier that could not start the program, and runs the program as a host that keeps
// nothing does.
func (r *remote) recarry(old *kept) {
	r.mu.Lock()
	if r.carrier != carrier(old) || r.finished || r.started {
		r.mu.Unlock()
		return
	}
	r.carrier = nil
	old.mu.Lock()
	r.queued, old.queued = old.queued, nil
	old.mu.Unlock()
	r.mu.Unlock()
	old.stop()
	r.carry(bareRaw)
}

// carry gives the program a carrier of the kind its host has, when it has none. A program an earlier server
// started on a host that keeps none ended with that server's connection.
func (r *remote) carry(kind string) {
	r.mu.Lock()
	if r.carrier != nil || r.finished {
		r.mu.Unlock()
		return
	}
	if kind == bareRaw && r.started {
		r.mu.Unlock()
		r.finish(-1, "the program ended with its connection: "+r.h.cfg.Name+" keeps no program")
		return
	}
	var c carrier
	if kind == bareRaw {
		c = newRaw(r)
	} else {
		c = newKept(r, r.queued)
		r.queued = nil
	}
	r.carrier = c
	r.mu.Unlock()
	c.start()
	r.h.poke()
}
