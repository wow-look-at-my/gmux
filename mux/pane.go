// pane.go holds the pane: one program on a terminal, and the screen it draws.

package mux

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wow-look-at-my/go-tmux/keys"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/vt"
	"github.com/wow-look-at-my/tml/input"
)

// syncLimit is how long a program may hold synchronized output open before its frame is shown anyway.
const syncLimit = 200 * time.Millisecond

// drainGrace is how long output still in the terminal is read after the program ends.
const drainGrace = 50 * time.Millisecond

// Pane is one program on a terminal.
type Pane struct {
	ID      int
	mux     *Mux
	window  *Window
	backend Backend

	// visible is set while the pane's window is the one its session shows.
	visible atomic.Bool

	mu         sync.Mutex
	screen     *vt.Screen
	cols, rows int
	// offset is how many lines back in history the view starts. Zero is the live screen.
	offset    int
	sel       selection
	process   Process
	command   string
	startDir  string
	syncSince time.Time
	link      LinkInfo
	taps      map[int]func([]byte)
	tapID     int

	inMu     sync.Mutex
	in       []byte
	inSignal chan struct{}
}

// startPane starts a program on a new terminal of the given size. The caller holds the multiplexer's lock.
func (m *Mux) startPane(w *Window, spawn Spawn, cols, rows int) (*Pane, error) {
	if spawn.Host != "" {
		return m.startRemote(w, spawn, cols, rows)
	}
	cmd := pty.Command{Dir: spawn.Dir, Cols: cols, Rows: rows}
	if len(spawn.Command) > 0 {
		cmd.Path, cmd.Args = spawn.Command[0], spawn.Command[1:]
	} else {
		// A leading dash in the name is how a shell is told it is a login shell.
		cmd.Path = m.cfg.Shell
		cmd.Argv0 = "-" + filepath.Base(cmd.Path)
	}
	if cmd.Dir != "" {
		if info, err := os.Stat(cmd.Dir); err != nil || !info.IsDir() {
			cmd.Dir = ""
		}
	}
	p := m.newPane(w, cols, rows, spawn.Dir, filepath.Base(cmd.Path))
	cmd.Env = m.environ(w.session, p)
	// The pane holds its lock while the program starts, so no output reaches a screen before its callbacks are set.
	p.mu.Lock()
	backend, err := startLocal(cmd, p)
	if err != nil {
		p.mu.Unlock()
		return nil, err
	}
	p.attach(backend)
	p.mu.Unlock()
	p.run()
	return p, nil
}

// startRemote starts a program on another host. The pane exists at once and shows the link until the host
// answers. The caller holds the multiplexer's lock.
func (m *Mux) startRemote(w *Window, spawn Spawn, cols, rows int) (*Pane, error) {
	if m.cfg.Hosts == nil {
		return nil, errors.New("this server starts programs on no other host")
	}
	command := spawn.Host
	if len(spawn.Command) > 0 {
		command = filepath.Base(spawn.Command[0])
	}
	p := m.newPane(w, cols, rows, spawn.Dir, command)
	remote := RemoteSpawn{
		Command: spawn.Command, Dir: spawn.Dir, Env: []string{"TERM=" + m.cfg.Term}, Cols: cols, Rows: rows,
	}
	p.mu.Lock()
	backend, err := m.cfg.Hosts.Spawn(spawn.Host, remote, p)
	if err != nil {
		p.mu.Unlock()
		return nil, err
	}
	p.attach(backend)
	p.link = LinkInfo{Host: spawn.Host, State: LinkStarting, Since: time.Now()}
	p.mu.Unlock()
	p.run()
	return p, nil
}

// newPane makes a pane with a blank screen and no program yet. The caller holds the multiplexer's lock.
func (m *Mux) newPane(w *Window, cols, rows int, startDir, command string) *Pane {
	m.nextID.pane++
	p := &Pane{
		ID: m.nextID.pane, mux: m, window: w, cols: cols, rows: rows,
		startDir: startDir, command: command, inSignal: make(chan struct{}, 1),
	}
	p.screen = vt.New(cols, rows, vt.Options{Scrollback: m.cfg.Scrollback})
	p.bind(p.screen)
	return p
}

// attach gives the pane the backend its program runs on. The caller holds the pane's lock.
func (p *Pane) attach(b Backend) {
	p.backend = b
	p.bind(p.screen)
}

// bind points a screen's callbacks at the pane. A screen answers the program's queries only when its backend
// does not answer them itself. The caller holds the pane's lock, or has the screen to itself.
func (p *Pane) bind(screen *vt.Screen) {
	session := p.window.session
	screen.OnBell(p.bell)
	screen.OnTitle(func(string) { p.mux.emit(Event{Kind: Changed, Session: session}) })
	screen.OnClipboard(func(data []byte) {
		p.mux.emit(Event{Kind: Clipboard, Session: session, Text: string(data)})
	})
	screen.OnReply(nil)
	if p.backend != nil && p.backend.Answers() {
		screen.OnReply(p.Input)
	}
}

// run starts the goroutines that feed the program its input and take the pane away once the program ends.
func (p *Pane) run() {
	go p.write()
	go func() {
		<-p.backend.Done()
		p.mux.paneExited(p)
	}()
}

// environ is the environment of a pane's program: the session's, with the terminal's own variables set.
func (m *Mux) environ(s *Session, p *Pane) []string {
	set := map[string]string{
		"TERM":      m.cfg.Term,
		"COLORTERM": "truecolor",
		"GMUX":      m.cfg.Socket,
		"GMUX_PANE": strconv.Itoa(p.ID),
	}
	env := make([]string, 0, len(s.env)+len(set))
	for _, entry := range s.env {
		name, _, _ := strings.Cut(entry, "=")
		if _, replaced := set[name]; !replaced {
			env = append(env, entry)
		}
	}
	for _, name := range []string{"TERM", "COLORTERM", "GMUX", "GMUX_PANE"} {
		env = append(env, name+"="+set[name])
	}
	return env
}

// Output feeds output of the program to the screen.
func (p *Pane) Output(b []byte) {
	p.mu.Lock()
	p.screen.Write(b)
	for _, tap := range p.taps {
		tap(b)
	}
	held := p.holdsFrame()
	p.mu.Unlock()
	if !held {
		p.mux.output(p)
	}
}

// Replace gives the pane a new screen built from a snapshot. Bracketed paste and focus reports carry over, because
// a snapshot cannot say whether the program asked for them.
func (p *Pane) Replace(snap Snapshot) {
	screen := vt.New(max(1, snap.Cols), max(1, snap.Rows), vt.Options{Scrollback: p.mux.cfg.Scrollback})
	_, _ = screen.Write(snap.Bytes)
	p.mu.Lock()
	old := p.screen.Modes()
	if old.BracketedPaste {
		_, _ = screen.Write([]byte("\x1b[?2004h"))
	}
	if old.FocusEvents {
		_, _ = screen.Write([]byte("\x1b[?1004h"))
	}
	if cols, rows := screen.Size(); cols != p.cols || rows != p.rows {
		screen.Resize(p.cols, p.rows)
	}
	p.bind(screen)
	p.screen = screen
	p.offset = min(p.offset, screen.HistoryLen())
	p.sel = selection{}
	p.syncSince = time.Time{}
	p.mu.Unlock()
	p.mux.emit(Event{Kind: Changed, Session: p.window.session})
}

// Tap calls fn with each piece of the program's output, under the pane's lock, once the screen took it. fn must not
// block and must not call back into the pane. The function Tap returns stops the calls.
func (p *Pane) Tap(fn func(b []byte)) (stop func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.taps == nil {
		p.taps = map[int]func([]byte){}
	}
	p.tapID++
	id := p.tapID
	p.taps[id] = fn
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.taps, id)
	}
}

// Snapshot calls fn with the pane's screen, under the pane's lock.
func (p *Pane) Snapshot(fn func(screen *vt.Screen)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fn(p.screen)
}

// Link keeps what the backend says about the connection to the program's host.
func (p *Pane) Link(info LinkInfo) {
	p.mu.Lock()
	p.link = info
	p.mu.Unlock()
	p.mux.emit(Event{Kind: Changed, Session: p.window.session})
}

// Wake asks for a frame of the pane.
func (p *Pane) Wake() { p.mux.output(p) }

// holdsFrame reports whether the program asked for its output to be shown as one frame, and that frame is still
// open. The caller holds the pane's lock.
func (p *Pane) holdsFrame() bool {
	if !p.screen.Modes().Sync {
		p.syncSince = time.Time{}
		return false
	}
	if p.syncSince.IsZero() {
		p.syncSince = time.Now()
	}
	return time.Since(p.syncSince) < syncLimit
}

// output tells the watchers a pane drew. Output nobody can see marks its window instead, one time.
func (m *Mux) output(p *Pane) {
	if p.visible.Load() {
		m.emit(Event{Kind: Dirty, Session: p.window.session})
		return
	}
	if !p.window.activity.Swap(true) {
		m.emit(Event{Kind: Changed, Session: p.window.session})
	}
}

// bell marks the pane's window when it rings out of sight.
func (p *Pane) bell() {
	if !p.visible.Load() && !p.window.bell.Swap(true) {
		p.mux.emit(Event{Kind: Changed, Session: p.window.session})
	}
}

// write sends queued input to the program. Input goes through a queue so that no caller waits on a program that
// does not read.
func (p *Pane) write() {
	for {
		select {
		case <-p.inSignal:
		case <-p.backend.Done():
			return
		}
		for {
			p.inMu.Lock()
			pending := p.in
			p.in = nil
			p.inMu.Unlock()
			if len(pending) == 0 {
				break
			}
			if err := p.backend.Write(pending); err != nil {
				return
			}
		}
	}
}

// Input queues bytes for the program to read.
func (p *Pane) Input(b []byte) {
	if len(b) == 0 {
		return
	}
	p.inMu.Lock()
	p.in = append(p.in, b...)
	p.inMu.Unlock()
	select {
	case p.inSignal <- struct{}{}:
	default:
	}
}

// keyModes is the part of the program's terminal modes that decides how input is encoded. The caller holds the
// pane's lock.
func (p *Pane) keyModes() keys.Modes {
	modes := p.screen.Modes()
	return keys.Modes{AppCursor: modes.AppCursor, BracketedPaste: modes.BracketedPaste, MouseSGR: modes.MouseSGR}
}

// Key sends a key press to the program, and returns the view to the live screen. It reports whether that changed
// what the pane shows: a view that was scrolled back, or a selection that was on.
func (p *Pane) Key(key input.Key) (changed bool) {
	p.mu.Lock()
	if console := p.console(); console != nil {
		p.mu.Unlock()
		console.Input(keys.Encode(key, keys.Modes{}))
		return false
	}
	modes := p.keyModes()
	changed = p.offset != 0 || p.sel.on
	p.offset = 0
	p.sel = selection{}
	p.mu.Unlock()
	p.Input(keys.Encode(key, modes))
	return changed
}

// Paste sends pasted text to the program.
func (p *Pane) Paste(text string) {
	p.mu.Lock()
	if console := p.console(); console != nil {
		p.mu.Unlock()
		console.Input([]byte(text))
		return
	}
	modes := p.keyModes()
	p.offset = 0
	p.mu.Unlock()
	p.Input(keys.Paste(text, modes))
}

// console is the connection's terminal while the connection waits for the
// user, else nil. Keys and pastes go there then.
func (p *Pane) console() Console {
	if p.link.State != LinkWaiting {
		return nil
	}
	return p.link.Console
}

// Modes is the terminal modes the program has set.
func (p *Pane) Modes() vt.Modes {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.screen.Modes()
}

// Mouse sends a pointer event at a cell of the pane to the program, when the program asked for that kind of event.
// It reports whether the program takes the pointer at all.
func (p *Pane) Mouse(event input.Mouse, x, y int) bool {
	p.mu.Lock()
	modes := p.screen.Modes()
	encoding := p.keyModes()
	waiting := p.console() != nil
	p.mu.Unlock()
	if modes.Mouse == vt.MouseOff || waiting {
		return false
	}
	wanted := false
	switch event.Action {
	case input.Press, input.Wheel:
		wanted = true
	case input.Release:
		wanted = modes.Mouse != vt.MouseX10
	case input.Motion:
		held := event.Button != input.ButtonNone
		wanted = modes.Mouse == vt.MouseAny || (modes.Mouse == vt.MouseButton && held)
	}
	if wanted {
		p.Input(keys.Mouse(event, x, y, encoding))
	}
	return true
}

// resize gives the terminal a new size. A pane that already has it is left alone.
func (p *Pane) resize(cols, rows int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cols == p.cols && rows == p.rows {
		return
	}
	p.cols, p.rows = cols, rows
	p.screen.Resize(cols, rows)
	p.offset = min(p.offset, p.screen.HistoryLen())
	p.sel = selection{}
	p.backend.Resize(cols, rows)
}

// close ends the pane's program. The pane leaves its window once the program is gone.
func (p *Pane) close() { p.backend.Close() }

// Refresh reads what the pane's terminal runs in the foreground. It reports whether that changed.
func (p *Pane) Refresh() bool {
	process := p.backend.Process()
	p.mu.Lock()
	defer p.mu.Unlock()
	changed := process != p.process
	p.process = process
	return changed
}

// commandName is the name of the program in the foreground, or of the one the pane was started with.
func (p *Pane) commandName() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.process.Name != "" {
		return p.process.Name
	}
	return p.command
}

// Dir is the working directory of the program in the foreground. A host that cannot say falls back to what the
// program reported about itself, then to where the pane started.
func (p *Pane) Dir() string {
	if dir := p.backend.Process().Dir; dir != "" {
		return dir
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if dir := p.screen.Cwd(); dir != "" {
		return dir
	}
	return p.startDir
}

// PaneInfo describes a pane for a status bar.
type PaneInfo struct {
	ID      int
	Command string
	Dir     string
	Title   string
	Cols    int
	Rows    int
	// Offset is how far back the view is scrolled, and History how far it could be.
	Offset  int
	History int
	// Host is where the program runs. Empty is this machine.
	Host string
	// Link is the state of the connection to the host, since a time, with the last thing it said.
	Link    LinkState
	Since   time.Time
	Message string
}

// Info describes the pane from what the last Refresh read.
func (p *Pane) Info() PaneInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	info := PaneInfo{
		ID: p.ID, Command: p.process.Name, Dir: p.process.Dir, Title: p.screen.Title(),
		Cols: p.cols, Rows: p.rows, Offset: p.offset, History: p.screen.HistoryLen(),
		Host: p.backend.Host(), Link: p.link.State, Since: p.link.Since, Message: p.link.Message,
	}
	if info.Command == "" {
		info.Command = p.command
	}
	if info.Dir == "" {
		info.Dir = p.screen.Cwd()
	}
	if info.Dir == "" {
		info.Dir = p.startDir
	}
	return info
}

// Capture is the text now on the pane's screen.
func (p *Pane) Capture() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.screen.String()
}
