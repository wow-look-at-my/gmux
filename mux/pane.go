// pane.go holds the pane: one program on a terminal, and the screen it draws.

package mux

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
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

// redrawGrace is how long output after a new size counts as the program's answer to that size.
const redrawGrace = 500 * time.Millisecond

// Pane is one program on a terminal.
type Pane struct {
	ID  int
	mux *Mux
	// window is the pane's own window: the first of windows. The multiplexer's lock guards it.
	window *Window
	// windows is every window that shows the pane, its own first.
	windows atomic.Pointer[[]*Window]
	backend Backend

	// visible is set while the pane's window is the one its session shows.
	visible atomic.Bool
	// activity and belled are set by output and by a bell while nobody can see the pane.
	activity, belled atomic.Bool
	// drew is set by output, and taken by the next look at the status.
	drew atomic.Bool
	// redrawing is the number of the newest resize while its redrawGrace runs, else zero.
	resizes, redrawing atomic.Int64

	statusMu sync.Mutex
	status   paneStatus
	// bells counts the bells of the program, seen or not.
	bells atomic.Int64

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
	// focused is the clients whose terminal has the focus while this pane has it.
	focused map[int]bool
	// clipAsks are the questions about the clipboard that no terminal answered yet.
	clipAsks []clipAsk

	inMu sync.Mutex
	// in is the input that waits, a piece for each call of Input. A piece is one whole key or report.
	in       [][]byte
	inSignal chan struct{}
	// typed is set once a user sent the program anything.
	typed atomic.Bool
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
	backend.SetCellSize(m.cellSize())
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
		Command: spawn.Command, Dir: spawn.Dir, Cols: cols, Rows: rows,
		// tmux on the host gives its own name. The pane's stands over it.
		Env: append([]string{"TERM=" + m.cfg.Term}, m.named()...),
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
		ID: m.nextID.pane, mux: m, cols: cols, rows: rows,
		startDir: startDir, command: command, inSignal: make(chan struct{}, 1),
	}
	p.setWindows(w)
	p.screen = vt.New(cols, rows, vt.Options{Scrollback: m.cfg.Scrollback, Codepoints: m.codepoints()})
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
	screen.OnBell(p.bell)
	screen.OnTitle(func(string) { p.tell(Event{Kind: Changed}) })
	screen.OnClipboard(func(data []byte) { p.tell(Event{Kind: Clipboard, Text: string(data)}) })
	// The clipboard is the terminal's on every host: tmux there keeps a program's question to itself.
	screen.OnClipboardAsk(p.askClipboard)
	screen.OnProgress(func(progress vt.Progress) {
		p.progressed(progress)
		p.tell(Event{Kind: Changed})
	})
	screen.OnStatus(p.stated)
	screen.OnNotify(func(title, body string) {
		p.mark()
		p.once(Event{Kind: Notify, Pane: p, Title: title, Text: body})
	})
	p.mux.describe(screen)
	screen.OnReply(nil)
	if p.backend != nil && p.backend.Answers() {
		screen.OnReply(p.Input)
	}
	// A picture is the pane's own business on every host: no tmux there answers for one.
	screen.OnPictureReply(p.Input)
	screen.OnPictureFile(nil)
	if p.backend != nil && p.backend.Host() == "" {
		// Only a program on this machine names a file this server can read.
		screen.OnPictureFile(readPicture)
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
	names := []string{"TERM", "COLORTERM", "GMUX", "GMUX_PANE"}
	set := map[string]string{
		"TERM":      m.cfg.Term,
		"COLORTERM": "truecolor",
		"GMUX":      m.cfg.Socket,
		"GMUX_PANE": strconv.Itoa(p.ID),
	}
	if dir := m.cfg.Terminfo; dir != "" {
		names = append(names, "TERMINFO")
		set["TERMINFO"] = dir
		// The entries the session read before stay in reach, after the pane's own. The empty last place is the
		// host's database.
		if old := lookupEnv(s.env, "TERMINFO"); old != "" && old != dir {
			names = append(names, "TERMINFO_DIRS")
			set["TERMINFO_DIRS"] = old + ":" + lookupEnv(s.env, "TERMINFO_DIRS")
		}
	}
	if lookupEnv(s.env, "TERM_PROGRAM") == "" {
		for _, entry := range m.named() {
			name, value, _ := strings.Cut(entry, "=")
			names = append(names, name)
			set[name] = value
		}
	}
	env := make([]string, 0, len(s.env)+len(set))
	for _, entry := range s.env {
		name, _, _ := strings.Cut(entry, "=")
		if _, replaced := set[name]; !replaced {
			env = append(env, entry)
		}
	}
	for _, name := range names {
		env = append(env, name+"="+set[name])
	}
	return env
}

// lookupEnv is the value of a variable in an environment, or nothing.
func lookupEnv(env []string, name string) string {
	value := ""
	for _, entry := range env {
		if v, ok := strings.CutPrefix(entry, name+"="); ok {
			value = v
		}
	}
	return value
}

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
		p.tell(Event{Kind: Dirty})
	}
	// A shell draws its prompt again for a new size, which is no news.
	if p.looked() || p.redrawing.Load() != 0 {
		return
	}
	// The first output marks the pane's tab, and its window.
	if ws := p.shownIn(); len(ws) > 0 {
		tab, window := !p.activity.Swap(true), !ws[0].activity.Swap(true)
		if tab || window {
			m.emit(Event{Kind: Changed, Session: ws[0].session})
		}
	}
}

// bell rings the terminal of every client, and marks the pane's window when it rings out of sight.
func (p *Pane) bell() {
	p.bells.Add(1)
	p.mark()
	p.once(Event{Kind: Bell, Pane: p})
}

// once sends an event about the pane one time, for the session of its own
// window.
func (p *Pane) once(event Event) {
	if ws := p.shownIn(); len(ws) > 0 {
		event.Session = ws[0].session
		p.mux.emit(event)
	}
}

// mark marks the window of a pane that wants attention while nobody looks at it.
func (p *Pane) mark() {
	if ws := p.shownIn(); len(ws) > 0 && !p.looked() {
		tab, window := !p.belled.Swap(true), !ws[0].bell.Swap(true)
		if tab || window {
			p.mux.emit(Event{Kind: Changed, Session: ws[0].session})
		}
	}
}

// stated takes what the program says of itself through its terminal.
func (p *Pane) stated(said vt.Status) {
	report := Report{Hold: true, Note: said.Message}
	switch said.State {
	case vt.StatusWorking:
		report.Status = Working
	case vt.StatusBlocked:
		report.Status = Asking
	case vt.StatusDone, vt.StatusError:
		report.Status = Waiting
	}
	p.mux.Say(p, report)
}

// looked reports whether the pane is on screen in its session, and a client shows a session that has it.
func (p *Pane) looked() bool {
	if !p.visible.Load() {
		return false
	}
	return slices.ContainsFunc(p.shownIn(), func(w *Window) bool { return w.session.watched.Load() })
}

// setWindows records the windows that show the pane, its own first. The caller holds the multiplexer's lock.
func (p *Pane) setWindows(ws ...*Window) {
	ws = append([]*Window(nil), ws...)
	p.windows.Store(&ws)
	p.window = ws[0]
}

// shownIn is every window that shows the pane, its own first.
func (p *Pane) shownIn() []*Window {
	if ws := p.windows.Load(); ws != nil {
		return *ws
	}
	return nil
}

// tell sends an event about the pane to each session with a window that shows it.
func (p *Pane) tell(event Event) {
	ws := p.shownIn()
	for i, w := range ws {
		if !slices.ContainsFunc(ws[:i], func(other *Window) bool { return other.session == w.session }) {
			event.Session = w.session
			p.mux.emit(event)
		}
	}
}

// write sends queued input to the program, each piece in a write of its own.
// Pieces written as one reach the program in the parts the terminal cut them
// into. A program takes an escape with nothing after it for the escape key.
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
			for _, piece := range pending {
				if err := p.backend.Write(piece); err != nil {
					return
				}
			}
		}
	}
}

// Type queues bytes a user sent for the program to read. A pane somebody typed into may run what they started.
func (p *Pane) Type(b []byte) {
	p.typed.Store(true)
	p.redrawing.Store(0)
	p.Input(b)
}

// Input queues bytes for the program to read.
func (p *Pane) Input(b []byte) {
	if len(b) == 0 {
		return
	}
	p.inMu.Lock()
	p.in = append(p.in, append([]byte(nil), b...))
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
	encoding := keys.Modes{
		AppCursor: modes.AppCursor, BracketedPaste: modes.BracketedPaste, MouseSGR: modes.MouseSGR,
		Keyboard: modes.Keyboard, OtherKeys: modes.OtherKeys, MousePixels: modes.MousePixels,
	}
	if width, height, known := p.screen.CellSize(); known {
		encoding.CellWidth, encoding.CellHeight = width, height
	}
	return encoding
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
	p.typed.Store(true)
	p.redrawing.Store(0)
	modes := p.keyModes()
	if key.Action == input.Release || key.Modifier() {
		// Such a key types nothing, so the view stays where it is.
		p.mu.Unlock()
		p.Input(keys.Encode(key, modes))
		return false
	}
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
	p.Type(keys.Paste(text, modes))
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
	resize := p.resizes.Add(1)
	p.redrawing.Store(resize)
	time.AfterFunc(redrawGrace, func() { p.redrawing.CompareAndSwap(resize, 0) })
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
	// Exit is the status of the last command, where a shell reported one. Exited is false while a command runs.
	Exit   int
	Exited bool
	// Keyboard is the flags of the kitty keyboard protocol the program asked for.
	Keyboard int
	// Host is where the program runs. Empty is this machine.
	Host string
	// Link is the state of the connection to the host, since a time, with the last thing it said.
	Link    LinkState
	Since   time.Time
	Message string
	// Prompt is set while the connection asks the user something.
	Prompt bool
	// Status is what the program does, and Note what it waits for.
	Status Status
	Note   string
}

// Info describes the pane from what the last Refresh read.
func (p *Pane) Info() PaneInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	info := PaneInfo{
		ID: p.ID, Command: p.process.Name, Dir: p.process.Dir, Title: p.screen.Title(),
		Cols: p.cols, Rows: p.rows, Offset: p.offset, History: p.screen.HistoryLen(),
		Host: p.backend.Host(), Link: p.link.State, Since: p.link.Since, Message: p.link.Message, Prompt: p.link.Prompt,
	}
	info.Status, info.Note = p.Status()
	info.Exit, info.Exited = p.screen.Exit()
	info.Keyboard = p.screen.Modes().Keyboard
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
