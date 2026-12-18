// kept.go holds the carrier of a program that a host keeps with script. The carrier has a link of its own. It
// reads the program's output from the offset this server has, and types into the program.

package hosts

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/mux"
)

const (
	// keptGrace is how long a pane still shows its program after the connection to it ended.
	keptGrace = 2 * time.Second
	// keptAgain is how long a connection must last, when it brought no output, for the next one to start at once.
	keptAgain = time.Second
	// keptReplay is the most output a host has kept when a pane with no screen takes it: sh/lib.sh keeps files of
	// a fixed size, and the holder keeps the newest of them.
	keptReplay = 64 << 20
)

// kept is the carrier of a program that a host keeps with script.
type kept struct {
	r    *remote
	link *link.Link

	mu       sync.Mutex
	state    link.State
	promptAt time.Time
	// downAt is when the link left the up phase. Zero while it is up, and before it ever was.
	downAt time.Time
	// offset is how many bytes of the program's output this server has.
	offset int64
	// fresh is set until a connection gave the pane a screen.
	fresh bool
	// out is the input of the connection there is now, while it takes what the user types.
	out    io.Writer
	queued []byte
	// over is set once the keeper said how the program ended.
	over    *keptEntry
	shows   mux.Process
	stopped bool

	// typing lets one writer at a time reach the connection, so input stays in order.
	typing sync.Mutex
}

// newKept makes the carrier of a program. queued is the input that waited for the program.
func newKept(r *remote, queued []byte) *kept {
	k := &kept{r: r, fresh: true, queued: queued}
	h := r.h
	k.link = link.New(link.Options{
		Name: h.cfg.Name, Transport: h.cfg.Transport(), Driver: k, Notify: k.changed, Wake: r.sink.Wake,
		Retry: h.m.o.Retry, Patience: h.m.o.Patience, Gate: h.m.gate(h.cfg),
	})
	k.state = k.link.State()
	return k
}

func (k *kept) start() { k.link.Connect() }

// Command is the line of one connection to the program.
func (k *kept) Command() []string { return keptLine(k.r.h.m.o.Owner) }

// header is the first line a connection sends: what to do with which program, from which offset, at which size.
// A program the host has not started yet goes with it.
func (k *kept) header() string {
	r := k.r
	r.mu.Lock()
	started, cols, rows := r.started, r.cols, r.rows
	r.mu.Unlock()
	k.mu.Lock()
	offset := k.offset
	k.mu.Unlock()
	words := []string{"attach", r.key, strconv.FormatInt(offset, 10), itoa(cols), itoa(rows)}
	if !started {
		words[0] = "start"
		words = append(words, spawnWords("", r.spawn.Dir, spawnEnv(r.spawn.Env), r.spawn.Command)[1:]...)
	}
	return strings.Join(words, " ") + "\n"
}

// Run speaks to the script of the program over one connection.
func (k *kept) Run(ctx context.Context, in io.Reader, out io.Writer, up func()) error {
	if _, err := io.WriteString(out, k.header()); err != nil {
		return err
	}
	br := bufio.NewReaderSize(in, 64<<10)
	line, err := br.ReadString('\n')
	if err != nil {
		if line = strings.TrimSpace(line); line != "" {
			return fmt.Errorf("%s did not start its script: %s", k.r.h.cfg.Name, line)
		}
		return err
	}
	answer, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), keptMark)
	if !ok {
		return fmt.Errorf("%s did not start its script: %s", k.r.h.cfg.Name, strings.TrimSpace(line))
	}
	verb, rest, _ := strings.Cut(answer, " ")
	switch verb {
	case "gone":
		up()
		k.r.finish(-1, "the program ended while its host was out of reach")
		return nil
	case "fail":
		// A host that cannot keep this program still runs it, on the terminal of a connection.
		up()
		k.r.h.logf("%s: script keeps no program there (%s): the program ends with its connection", k.r.h.cfg.Name, rest)
		k.r.recarry(k)
		return nil
	case "run", "exit":
	default:
		return fmt.Errorf("%s answered %q", k.r.h.cfg.Name, answer)
	}
	fields := strings.Fields(rest)
	status := 0
	if verb == "exit" && len(fields) == 3 {
		status, _ = strconv.Atoi(fields[0])
		fields = fields[1:]
	}
	if len(fields) != 2 {
		return fmt.Errorf("%s answered %q", k.r.h.cfg.Name, answer)
	}
	from, err1 := strconv.ParseInt(fields[0], 10, 64)
	total, err2 := strconv.ParseInt(fields[1], 10, 64)
	if err1 != nil || err2 != nil || from > total {
		return fmt.Errorf("%s answered %q", k.r.h.cfg.Name, answer)
	}
	if verb == "run" {
		// The connection takes input before the link says that it is up, so no key is lost between both.
		k.typeInto(out)
		defer k.typeInto(nil)
	}
	up()
	if err := k.begin(br, from, total); err != nil {
		return err
	}
	if verb == "exit" {
		// The program is over, so the host sends the rest of its output and no more.
		if err := k.copy(br, max(0, total-k.at())); err != nil {
			return err
		}
		k.done(status, "")
		return nil
	}
	started := time.Now()
	before := k.at()
	err = k.copy(br, -1)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if k.finished() {
		return nil
	}
	if errors.Is(err, io.EOF) && (k.at() > before || time.Since(started) >= keptAgain) {
		return link.ErrAgain
	}
	return nil
}

// begin takes the start of a connection's output. A pane with no screen yet gets one: the output the host kept
// before now is its content, and nothing in it is answered. A host that no longer has the output from this server's
// offset on says so in the pane.
func (k *kept) begin(br *bufio.Reader, from, total int64) error {
	r := k.r
	r.mu.Lock()
	r.started = true
	cols, rows := r.cols, r.rows
	r.mu.Unlock()
	k.mu.Lock()
	fresh, have := k.fresh, k.offset
	k.fresh = false
	k.mu.Unlock()
	if !fresh {
		if from > have {
			k.mu.Lock()
			k.offset = from
			k.mu.Unlock()
			r.sink.Output([]byte(fmt.Sprintf("\r\n[gmux: %s kept only the newest output: %d bytes before this are gone]\r\n",
				r.h.cfg.Name, from-have)))
		}
		return nil
	}
	if total-from > keptReplay {
		k.mu.Lock()
		k.fresh = true
		k.mu.Unlock()
		return fmt.Errorf("%s says it kept %d bytes of output, and a host keeps %d at most", r.h.cfg.Name, total-from, keptReplay)
	}
	old := make([]byte, total-from)
	if _, err := io.ReadFull(br, old); err != nil {
		k.mu.Lock()
		k.fresh = true
		k.mu.Unlock()
		return err
	}
	k.mu.Lock()
	k.offset = total
	k.mu.Unlock()
	r.sink.Replace(mux.Snapshot{Cols: cols, Rows: rows, Bytes: old})
	return nil
}

// copy gives the pane the output of the program until the connection ends, or for a count of bytes. A program the
// keeper said is over ends once all its output is here.
func (k *kept) copy(br *bufio.Reader, count int64) error {
	buf := make([]byte, 32<<10)
	for count != 0 {
		want := len(buf)
		if count > 0 && int64(want) > count {
			want = int(count)
		}
		n, err := br.Read(buf[:want])
		if n > 0 {
			k.mu.Lock()
			k.offset += int64(n)
			k.mu.Unlock()
			k.r.sink.Output(buf[:n])
			if count > 0 {
				count -= int64(n)
			}
			if k.settle() {
				return nil
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// at is the offset this server has.
func (k *kept) at() int64 {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.offset
}

func (k *kept) finished() bool {
	k.r.mu.Lock()
	defer k.r.mu.Unlock()
	return k.r.finished
}

// settle ends a program the keeper said is over once all its output is here, and reports whether it did.
func (k *kept) settle() bool {
	k.mu.Lock()
	over := k.over
	all := over != nil && k.offset >= over.total
	k.mu.Unlock()
	if !all {
		return false
	}
	k.done(over.status, "")
	return true
}

// done ends a program that is over on its host, and takes what the host kept of it away.
func (k *kept) done(status int, why string) {
	if b := k.r.h.conn(); b != nil {
		b.send("kill " + k.r.key)
	} else {
		k.r.h.killLater(k.r.key)
	}
	k.r.finish(status, why)
}

// typeInto makes out the place input goes, and types what waited for it. Nil ends that.
func (k *kept) typeInto(out io.Writer) {
	k.typing.Lock()
	defer k.typing.Unlock()
	k.mu.Lock()
	k.out = out
	queued := k.queued
	if out != nil {
		k.queued = nil
	}
	k.mu.Unlock()
	if out != nil && len(queued) > 0 {
		_, _ = out.Write(queued)
	}
}

// write types into the program. Input for a program the host has not started waits for it, and so does input in
// the moment between connections. Input while the link is down is dropped: keys that arrive minutes later are not
// what the user meant.
func (k *kept) write(b []byte) error {
	k.typing.Lock()
	defer k.typing.Unlock()
	k.r.mu.Lock()
	started := k.r.started
	k.r.mu.Unlock()
	k.mu.Lock()
	out := k.out
	if out == nil {
		between := !k.downAt.IsZero() && time.Since(k.downAt) < keptGrace
		if (!started || between) && len(k.queued)+len(b) <= queueLimit {
			k.queued = append(k.queued, b...)
		}
		k.mu.Unlock()
		return nil
	}
	k.mu.Unlock()
	// A connection that is ending takes nothing. The next one goes on.
	_, _ = out.Write(b)
	return nil
}

// resize sizes the terminal of the program on the host. A host out of reach gets the size with the next connection.
func (k *kept) resize(cols, rows int) {
	if b := k.r.h.conn(); b != nil {
		b.send("size " + k.r.key + " " + itoa(cols) + " " + itoa(rows))
	}
}

// end ends the program on the host, now or at the next connect.
func (k *kept) end() {
	k.r.mu.Lock()
	started := k.r.started
	k.r.mu.Unlock()
	switch b := k.r.h.conn(); {
	case b != nil:
		b.send("kill " + k.r.key)
	case started:
		k.r.h.killLater(k.r.key)
	}
}

// stop drops the link. The program stays on the host.
func (k *kept) stop() {
	k.mu.Lock()
	stopped := k.stopped
	k.stopped = true
	k.mu.Unlock()
	if !stopped {
		// The link's own goroutine may be the caller, and Close waits for that goroutine.
		go k.link.Close()
	}
}

func (k *kept) process() mux.Process {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.shows
}

// changed takes a new state of the link. The link calls it with no lock held.
func (k *kept) changed(s link.State) {
	k.mu.Lock()
	if s.Prompt && !k.state.Prompt {
		k.promptAt = time.Now()
		time.AfterFunc(promptGrace, k.r.h.poke)
	}
	if !s.Prompt {
		k.promptAt = time.Time{}
	}
	switch {
	case s.Phase == link.Up:
		k.downAt = time.Time{}
	case s.Phase == link.Idle:
		// A link the user stopped is down for good, and the pane says so at once.
		k.downAt = time.Time{}
	case k.state.Phase == link.Up:
		k.downAt = time.Now()
		time.AfterFunc(keptGrace, k.r.h.poke)
	}
	k.state = s
	k.mu.Unlock()
	k.r.h.poke()
}

// info is what the pane shows: the program while its own link is up, and for a moment after. Else the link's
// console and what it says.
func (k *kept) info(mux.LinkInfo) mux.LinkInfo {
	k.mu.Lock()
	defer k.mu.Unlock()
	s := k.state
	info := mux.LinkInfo{Host: k.r.h.cfg.Name, Since: s.Since, Message: s.Message, Console: k.link.Console()}
	prompting := s.Prompt && !k.promptAt.IsZero() && time.Since(k.promptAt) >= promptGrace
	info.Prompt = prompting
	switch {
	case s.Phase == link.Up:
		info.State = mux.LinkUp
	case s.Phase == link.Idle || prompting:
		info.State = mux.LinkWaiting
	case !k.downAt.IsZero() && time.Since(k.downAt) < keptGrace:
		info.State = mux.LinkUp
	case s.EverUp || s.Failure != link.None:
		info.State = mux.LinkStale
	default:
		info.State = mux.LinkStarting
	}
	return info
}

// listed takes what the keeper said of the program.
func (k *kept) listed(entry keptEntry, found bool) {
	if !found {
		return
	}
	switch entry.state {
	case "run":
		k.mu.Lock()
		k.shows = entry.process
		k.mu.Unlock()
	case "exit":
		k.mu.Lock()
		k.over = &entry
		k.mu.Unlock()
		k.settle()
	case "dead":
		k.done(-1, "what kept the program on "+k.r.h.cfg.Name+" is gone")
	}
}

func (k *kept) connect() { k.link.Connect() }

func (k *kept) disconnect() { k.link.Disconnect() }

// lost starts the link again: a connection whose host stopped answering can stay open with nothing on it.
func (k *kept) lost() {
	k.link.Disconnect()
	k.link.Connect()
}
