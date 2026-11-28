// control.go holds the server's half of control mode. A gmux on another host keeps its programs here through it:
// the commands are the ones of tmux's control mode that gmux's keeper sends. Each program is a session of this
// server, so a user here sees them with gmux session list.

package server

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
	"github.com/wow-look-at-my/go-tmux/vt"
)

// ControlVersion is what a control session says its version is. The far side knows a gmux by the prefix gmux.
var ControlVersion = "gmux"

const (
	// controlSession is the session a control client sees: the programs it keeps.
	controlSession = "$0"
	// controlQueue bounds the output a control client may fall behind on.
	controlQueue = 8 << 20
)

// control is one control-mode client.
type control struct {
	s    *Server
	id   int
	conn *net.UnixConn

	mu      sync.Mutex
	queue   [][]byte
	queued  int
	signal  chan struct{}
	closed  bool
	number  int
	taps    map[int]func()
	paused  map[int]bool
	defSize [2]int
	// mirror is the session a mirror's client shows. A keeper's client has none.
	mirror *mux.Session
}

// keeps is what the server knows of the sessions control clients made: their tags, by session id.
type keeps struct {
	mu   sync.Mutex
	tags map[int]string
}

// control serves one control-mode client until it leaves or the server closes. A target names the session a
// mirror's client shows. The server answers the request before the protocol starts. A client asking for a
// session that is not there fails where its user sees it.
func (s *Server) control(conn *net.UnixConn, reader *Reader, target string) {
	var mirror *mux.Session
	if target != "" {
		found, err := s.mux.Find(target)
		if err == nil && found.Name != target {
			err = fmt.Errorf("no session named %q", target)
		}
		if err != nil {
			_ = WriteMessage(conn, Response{Error: err.Error()})
			return
		}
		mirror = found
	}
	if err := WriteMessage(conn, Response{}); err != nil {
		return
	}
	s.mu.Lock()
	s.nextID++
	c := &control{
		s: s, id: s.nextID, conn: conn, signal: make(chan struct{}, 1), mirror: mirror,
		taps: map[int]func(){}, paused: map[int]bool{}, defSize: [2]int{mux.DefaultCols, mux.DefaultRows},
	}
	s.controls[c] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.controls, c)
		s.mu.Unlock()
		if mirror != nil {
			s.mux.Detach(mirror, c.id)
		}
		c.close()
	}()
	var stop func()
	if mirror != nil {
		stop = c.mirrorWatch()
	} else {
		stop = s.mux.Watch(func(event mux.Event) {
			if event.Kind == mux.Ended && s.keeps.forget(event.Session.ID) {
				c.note("%window-close @" + strconv.Itoa(event.Session.ID))
			}
		})
	}
	defer stop()
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		c.write()
	}()
	// The first block answers no command, the way tmux's answers the command that started it.
	c.block(0, nil, false)
	if mirror != nil {
		c.tapMirror()
	} else {
		c.tapAll()
	}
	lines := newLineReader(reader.Rest())
	for {
		line, err := lines.next()
		if err != nil {
			break
		}
		c.run(line)
	}
	c.close()
	<-writerDone
}

// run runs one command line. A command that fails ends the line, and tmux answers none of the commands after it.
func (c *control) run(line string) {
	cmds, err := tmuxctl.ParseLine(line)
	if err != nil {
		c.block(1, []string{err.Error()}, true)
		return
	}
	for _, cmd := range cmds {
		if !c.command(cmd) {
			return
		}
	}
}

// command runs one command and answers it. It reports whether the command worked.
func (c *control) command(cmd tmuxctl.Cmd) bool {
	if cmd[0] == "capture-pane" {
		return c.capture(cmd)
	}
	answer := c.answer
	if c.mirror != nil {
		answer = c.answerMirror
	}
	out, err := answer(cmd)
	if err != nil {
		c.block(1, []string{err.Error()}, true)
		return false
	}
	c.block(1, out, false)
	return true
}

// answer runs a command that is not a capture.
func (c *control) answer(cmd tmuxctl.Cmd) ([]string, error) {
	flags, args := parseFlags(cmd[1:], "dlpHPsuwZ")
	switch cmd[0] {
	case "display-message":
		if len(args) == 0 {
			return nil, nil
		}
		return []string{expand(args[0], map[string]string{"version": ControlVersion, "session_id": controlSession})}, nil
	case "refresh-client":
		return nil, nil
	case "set-option":
		return nil, c.setOption(flags, args)
	case "list-windows":
		return c.listWindows(flags["F"]), nil
	case "list-panes":
		return c.listPanes(flags["F"]), nil
	case "new-window":
		return c.newWindow(flags, args)
	case "resize-window":
		s, err := c.session(flags["t"])
		if err != nil {
			return nil, err
		}
		cols, _ := strconv.Atoi(flags["x"])
		rows, _ := strconv.Atoi(flags["y"])
		c.s.mux.Attach(s, c.id, cols, rows)
		return nil, nil
	case "send-keys":
		return nil, c.sendKeysTo(c.pane(flags["t"]))(flags, args)
	case "list-sessions":
		// The sessions a user made here, which a gmux on another host can show as they are.
		var names []string
		for _, info := range c.s.mux.List() {
			if _, kept := c.s.keeps.tag(info.ID); !kept {
				names = append(names, expand(flags["F"], map[string]string{"session_name": info.Name}))
			}
		}
		return names, nil
	case "kill-window":
		s, err := c.session(flags["t"])
		if err != nil {
			return nil, err
		}
		c.s.mux.KillSession(s)
		return nil, nil
	}
	return nil, fmt.Errorf("unknown command: %s", cmd[0])
}

// parseFlags splits a command's words into its flags and its arguments. A flag in bare takes no value. A word -- ends
// the flags.
func parseFlags(words []string, bare string) (map[string]string, []string) {
	flags := map[string]string{}
	var multi []string
	for i := 0; i < len(words); i++ {
		w := words[i]
		if w == "--" {
			return flags, append(multi, words[i+1:]...)
		}
		if len(w) < 2 || w[0] != '-' {
			return flags, append(multi, words[i:]...)
		}
		for j := 1; j < len(w); j++ {
			name := string(w[j])
			if strings.Contains(bare, name) {
				flags[name] = "1"
				continue
			}
			value := w[j+1:]
			if value == "" && i+1 < len(words) {
				i++
				value = words[i]
			}
			if name == "e" {
				// -e is given once for each variable.
				flags["e"] += value + "\x00"
			} else {
				flags[name] = value
			}
			break
		}
	}
	return flags, multi
}

// expand fills in a tmux format from some variables. A variable it does not know is empty, and ## is #.
func expand(format string, vars map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(format); i++ {
		if format[i] == '#' && i+1 < len(format) {
			switch format[i+1] {
			case '#':
				b.WriteByte('#')
				i++
				continue
			case '{':
				end := strings.IndexByte(format[i:], '}')
				if end > 0 {
					b.WriteString(vars[format[i+2:i+end]])
					i += end
					continue
				}
			}
		}
		b.WriteByte(format[i])
	}
	return b.String()
}

func (c *control) setOption(flags map[string]string, args []string) error {
	if len(args) < 2 {
		return nil
	}
	switch args[0] {
	case "@gmux":
		s, err := c.session(flags["t"])
		if err != nil {
			return err
		}
		c.s.keeps.set(s.ID, args[1])
	case "default-size":
		var cols, rows int
		if _, err := fmt.Sscanf(args[1], "%dx%d", &cols, &rows); err == nil && cols > 0 && rows > 0 {
			c.mu.Lock()
			c.defSize = [2]int{cols, rows}
			c.mu.Unlock()
		}
	}
	return nil
}

// kept is the sessions control clients made, oldest first.
func (c *control) kept() []*mux.Session {
	var out []*mux.Session
	for _, info := range c.s.mux.List() {
		if _, ok := c.s.keeps.tag(info.ID); !ok {
			continue
		}
		if s, err := c.s.mux.Find(info.Name); err == nil && s.ID == info.ID {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (c *control) listWindows(format string) []string {
	var lines []string
	for _, s := range c.kept() {
		p := c.s.mux.ActivePane(s)
		if p == nil {
			continue
		}
		info := p.Info()
		tag, _ := c.s.keeps.tag(s.ID)
		lines = append(lines, expand(format, map[string]string{
			"window_id": "@" + strconv.Itoa(s.ID), "pane_id": "%" + strconv.Itoa(p.ID), "@gmux": tag,
			"window_width": strconv.Itoa(info.Cols), "window_height": strconv.Itoa(info.Rows),
		}))
	}
	c.tapAll()
	return lines
}

func (c *control) listPanes(format string) []string {
	var lines []string
	for _, s := range c.kept() {
		p := c.s.mux.ActivePane(s)
		if p == nil {
			continue
		}
		info := p.Info()
		lines = append(lines, expand(format, map[string]string{
			"pane_id": "%" + strconv.Itoa(p.ID), "pane_current_command": info.Command, "pane_current_path": info.Dir,
			"pane_dead": "0", "pane_dead_status": "0", "window_id": "@" + strconv.Itoa(s.ID),
		}))
	}
	return lines
}

func (c *control) newWindow(flags map[string]string, argv []string) ([]string, error) {
	c.mu.Lock()
	size := c.defSize
	c.mu.Unlock()
	env := os.Environ()
	for _, entry := range strings.Split(flags["e"], "\x00") {
		if entry != "" {
			env = append(env, entry)
		}
	}
	s, err := c.s.mux.NewSession(mux.SessionOptions{
		Env: env, Cols: size[0], Rows: size[1], Exact: true,
		Spawn: mux.Spawn{Command: argv, Dir: expand(flags["c"], nil)},
	})
	if err != nil {
		return nil, err
	}
	c.s.mu.Lock()
	c.s.hadWork = true
	c.s.mu.Unlock()
	c.s.keeps.set(s.ID, "")
	p := c.s.mux.ActivePane(s)
	if p == nil {
		return nil, errors.New("the program ended at once")
	}
	c.tap(p)
	if flags["P"] == "" {
		return nil, nil
	}
	return []string{expand(flags["F"], map[string]string{
		"window_id": "@" + strconv.Itoa(s.ID), "pane_id": "%" + strconv.Itoa(p.ID),
	})}, nil
}

// sendKeysTo types into the pane a target named, or reports why there is none.
func (c *control) sendKeysTo(p *mux.Pane, err error) func(flags map[string]string, args []string) error {
	return func(flags map[string]string, args []string) error {
		if err != nil {
			return err
		}
		return sendKeys(p, flags, args)
	}
}

func sendKeys(p *mux.Pane, flags map[string]string, args []string) error {
	if flags["H"] != "" {
		var b []byte
		for _, word := range args {
			v, err := hex.DecodeString(word)
			if err != nil {
				return fmt.Errorf("not a byte in hex: %q", word)
			}
			b = append(b, v...)
		}
		p.Input(b)
		return nil
	}
	p.Input([]byte(strings.Join(args, "")))
	return nil
}

// capture answers capture-pane -X with a replay of the pane. The answer goes into the queue under the pane's
// lock, so output the pane takes after it follows it, and none before it does.
func (c *control) capture(cmd tmuxctl.Cmd) bool {
	flags, _ := parseFlags(cmd[1:], "pXeJNa")
	lookup := c.pane
	if c.mirror != nil {
		lookup = c.mirrorPane
	}
	p, err := lookup(flags["t"])
	if err == nil && flags["X"] == "" {
		err = errors.New("this host replays a pane with -X only")
	}
	if err != nil {
		c.block(1, []string{err.Error()}, true)
		return false
	}
	p.Snapshot(func(screen *vt.Screen) {
		cols, rows := screen.Size()
		c.mu.Lock()
		delete(c.paused, p.ID)
		c.mu.Unlock()
		c.block(1, tmuxctl.ReplayLines(cols, rows, screen.Replay()), false)
	})
	return true
}

// session is the kept session a window target names.
func (c *control) session(target string) (*mux.Session, error) {
	id, ok := tmuxctl.WindowID(target)
	if !ok {
		return nil, fmt.Errorf("can't find window: %s", target)
	}
	for _, s := range c.kept() {
		if s.ID == id {
			return s, nil
		}
	}
	return nil, fmt.Errorf("can't find window: %s", target)
}

// pane is the pane of a kept session a pane target names.
func (c *control) pane(target string) (*mux.Pane, error) {
	id, ok := tmuxctl.PaneID(target)
	if !ok {
		return nil, fmt.Errorf("can't find pane: %s", target)
	}
	for _, s := range c.kept() {
		if p := c.s.mux.ActivePane(s); p != nil && p.ID == id {
			return p, nil
		}
	}
	return nil, fmt.Errorf("can't find pane: %s", target)
}

// tapAll sends the output of every kept pane from now on.
func (c *control) tapAll() {
	for _, s := range c.kept() {
		if p := c.s.mux.ActivePane(s); p != nil {
			c.tap(p)
		}
	}
}

// tap sends a pane's output from now on, once.
func (c *control) tap(p *mux.Pane) {
	c.mu.Lock()
	if _, ok := c.taps[p.ID]; ok || c.closed {
		c.mu.Unlock()
		return
	}
	c.taps[p.ID] = func() {}
	c.mu.Unlock()
	id := "%" + strconv.Itoa(p.ID)
	stop := p.Tap(func(b []byte) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.paused[p.ID] || c.closed {
			return
		}
		if c.queued > controlQueue {
			c.paused[p.ID] = true
			c.push("%pause " + id + "\n")
			return
		}
		c.push("%output " + id + " " + tmuxctl.Escape(b) + "\n")
	})
	c.mu.Lock()
	c.taps[p.ID] = stop
	c.mu.Unlock()
}

// block queues the answer to one command.
func (c *control) block(flag int, lines []string, failed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	guard := fmt.Sprintf("%d %d %d", time.Now().Unix(), c.number, flag)
	c.number++
	var b strings.Builder
	b.WriteString("%begin " + guard + "\n")
	for _, line := range lines {
		b.WriteString(line + "\n")
	}
	if failed {
		b.WriteString("%error " + guard + "\n")
	} else {
		b.WriteString("%end " + guard + "\n")
	}
	c.push(b.String())
}

// note queues a notification.
func (c *control) note(text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.push(text + "\n")
}

// push queues text for the writer. The caller holds the lock.
func (c *control) push(text string) {
	if c.closed {
		return
	}
	c.queue = append(c.queue, []byte(text))
	c.queued += len(text)
	select {
	case c.signal <- struct{}{}:
	default:
	}
}

// write sends the queue to the client until the client closes.
func (c *control) write() {
	for range c.signal {
		c.mu.Lock()
		queue := c.queue
		c.queue, c.queued = nil, 0
		closed := c.closed
		c.mu.Unlock()
		for _, b := range queue {
			if _, err := c.conn.Write(b); err != nil {
				c.close()
				return
			}
		}
		if closed {
			return
		}
	}
}

// close stops the taps, says the client is done, and lets the writer finish.
func (c *control) close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.queue = append(c.queue, []byte("%exit\n"))
	c.closed = true
	taps := c.taps
	c.taps = map[int]func(){}
	c.mu.Unlock()
	for _, stop := range taps {
		stop()
	}
	select {
	case c.signal <- struct{}{}:
	default:
	}
	_ = c.conn.CloseRead()
}

func (k *keeps) set(id int, tag string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.tags == nil {
		k.tags = map[int]string{}
	}
	k.tags[id] = tag
}

func (k *keeps) tag(id int) (string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	tag, ok := k.tags[id]
	return tag, ok
}

// forget drops a session that ended, and reports whether a control client made it.
func (k *keeps) forget(id int) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	_, ok := k.tags[id]
	delete(k.tags, id)
	return ok
}

// lineReader reads the command lines of a control client.
type lineReader struct {
	r   io.Reader
	buf []byte
}

func newLineReader(r io.Reader) *lineReader { return &lineReader{r: r} }

func (l *lineReader) next() (string, error) {
	chunk := make([]byte, 32<<10)
	for {
		for i, b := range l.buf {
			if b == '\n' {
				line := strings.TrimSuffix(string(l.buf[:i]), "\r")
				l.buf = append(l.buf[:0], l.buf[i+1:]...)
				return line, nil
			}
		}
		n, err := l.r.Read(chunk)
		l.buf = append(l.buf, chunk[:n]...)
		if err != nil && n == 0 {
			return "", err
		}
	}
}
