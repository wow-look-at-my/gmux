// Package server is the process that outlives the terminals: it owns the sessions, and draws each attached client
// on the terminal that client handed over.
package server

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/keys"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/prs"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/stats"
	"github.com/wow-look-at-my/go-tmux/ui"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/input"
)

// idleLimit is how long a server with no session and no client stays up.
const idleLimit = 10 * time.Second

// Options configure a server.
type Options struct {
	// Socket is the path the server listens on.
	Socket string
	// Mux configures the panes.
	Mux mux.Config
	// NoStats leaves the host's load off the bars.
	NoStats bool
	// NoPRs leaves the pull request of a pane's branch off the bars: the server then asks GitHub nothing.
	NoPRs bool
	// AskGitHub asks GitHub about pull requests. Nil runs the gh command.
	AskGitHub prs.Asker
	// HostsFile is the file of the hosts the user named. Empty names none, and a host is then an ssh destination.
	HostsFile string
	// SSHConfig is the ssh config file whose hosts a user can pick a new pane's host from. Empty reads none.
	SSHConfig string
	// Exec runs a program in place of this process, for an upgrade. It returns only when it failed.
	Exec func(argv, env []string) error
	// Version is the release this server was built as. Empty is a build that is no release.
	Version string
	// StateFile is where the server keeps the sessions that hold programs on other hosts. Empty keeps none.
	StateFile string
	// FollowEvery is how often the server looks for new sessions on the hosts the user has a connection to.
	FollowEvery time.Duration
	// ControlIdle is how long a control client may send nothing before its connection counts as gone. Zero is a default.
	ControlIdle time.Duration
	// Logf receives what the server has to say. Nil discards it.
	Logf func(format string, args ...any)
}

// shutdownWait is how long a closing server waits for each host to take its last commands.
const shutdownWait = 2 * time.Second

// Server owns the sessions and the attached clients.
type Server struct {
	opts Options
	// id names this server's process (hosts.Options.ID).
	id    string
	mux   *mux.Mux
	hosts *hosts.Manager
	stats *stats.Sampler
	// prs is the pull requests of the checkouts the panes are in. It is nil on a server that asks GitHub nothing.
	prs *prs.Tracker
	ln  *net.UnixListener

	mu       sync.Mutex
	attached map[int]*attachment
	nextID   int
	busy     int
	lastUsed time.Time
	hadWork  bool
	// restarting is set while an upgrade hands the sessions over.
	restarting bool
	resume     chan struct{}
	// handed is the sessions the server before this left, until restore takes them.
	handed *handoff
	// keep is set by a kill that leaves the programs on other hosts running.
	keep bool

	saveMu    sync.Mutex
	saveTimer *time.Timer
	frozen    bool
	writeMu   sync.Mutex

	// controls are the control-mode clients, and keeps the sessions they made.
	controls map[*control]bool
	keeps    keeps

	closeOnce sync.Once
	done      chan struct{}
}

// attachment is one client's program.
type attachment struct {
	program *tml.Program
	client  *ui.Client
}

// New prepares a server. Nothing listens until Listen.
func New(opts Options) *Server {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	opts.Mux.Socket = opts.Socket
	opts.Mux.Gutter = ui.Gutter
	opts.Mux.TabRows = ui.TabRows
	file := opts.HostsFile
	s := &Server{
		opts: opts, id: rand.Text(), attached: map[int]*attachment{}, controls: map[*control]bool{}, done: make(chan struct{}),
		resume:   make(chan struct{}, 1),
		lastUsed: time.Now(),
	}
	s.hosts = hosts.New(hosts.Options{
		Registry: func() (hosts.Registry, error) {
			if file == "" {
				return hosts.Registry{}, nil
			}
			return hosts.Load(file)
		},
		Save: func(reg hosts.Registry) error {
			if file == "" {
				return errors.New("this server keeps no file of hosts")
			}
			return reg.Save(file)
		},
		Owner: hosts.Owner(opts.Socket), ID: s.id, Scrollback: opts.Mux.Scrollback, Logf: opts.Logf, SSHConfig: opts.SSHConfig,
		Orphans: s.adoptOrphans,
	})
	s.opts.Mux.Hosts = s.hosts
	s.mux = mux.New(s.opts.Mux)
	if !opts.NoPRs {
		s.prs = prs.New(prs.Options{Ask: opts.AskGitHub, Logf: opts.Logf})
	}
	return s
}

// Hosts is the hosts the server reaches.
func (s *Server) Hosts() *hosts.Manager { return s.hosts }

// Mux is the server's sessions.
func (s *Server) Mux() *mux.Mux { return s.mux }

// ErrRunning is what Listen reports when another server already answers on the socket.
var ErrRunning = errors.New("a server is already running on this socket")

// Listen takes the socket. A socket file nobody answers on is a dead server's, and is replaced.
func (s *Server) Listen() error {
	path := s.opts.Socket
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cannot create %s: %w", dir, err)
	}
	handed, ok, err := takeHandoff()
	if err != nil {
		return err
	}
	if ok {
		// The server before this left its socket open, and its sessions in the file.
		ln, err := inherit(handed.Listener)
		if err != nil {
			return err
		}
		s.ln, s.handed = ln, &handed
		if !s.opts.NoStats {
			s.stats = stats.Start(s.opts.Logf)
		}
		s.restore()
		return nil
	}
	if conn, err := net.DialTimeout("unix", path, time.Second); err == nil {
		conn.Close()
		return ErrRunning
	} else if errors.Is(err, syscall.ECONNREFUSED) {
		_ = os.Remove(path)
	}
	// The socket is the right to drive every session, so nobody else may open it.
	old := syscall.Umask(0o077)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	syscall.Umask(old)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w", path, err)
	}
	s.ln = ln
	if !s.opts.NoStats {
		s.stats = stats.Start(s.opts.Logf)
	}
	// Only the server that holds the socket takes back the sessions: servers never adopt the same programs.
	s.restore()
	return nil
}

// Serve answers clients until the server closes: on a kill, or once the last session has ended.
func (s *Server) Serve() error {
	stopWatch := s.mux.Watch(func(event mux.Event) {
		switch event.Kind {
		case mux.Ended:
			// The watcher must not call back into the multiplexer, so the check runs on its own goroutine.
			go s.closeIfEmpty()
			s.saveSoon()
		case mux.Changed:
			s.saveSoon()
		}
	})
	defer stopWatch()
	go s.tick()
	go s.follow(s.opts.FollowEvery)
	for {
		conn, err := s.ln.AcceptUnix()
		if errors.Is(err, net.ErrClosed) {
			// The sessions end after the listener closes. The process must not leave before them.
			<-s.done
			return nil
		}
		if err != nil && s.paused() {
			// An upgrade hands the socket over. Who connects now waits for the next server. A failed upgrade resumes this.
			<-s.resume
			_ = s.ln.SetDeadline(time.Time{})
			continue
		}
		if err != nil {
			return err
		}
		go s.handle(conn)
	}
}

// tick refreshes what the bars say about the running programs, and ends a server nobody uses.
func (s *Server) tick() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.mux.Refresh()
			s.watchPRs(false)
			if s.idle() {
				s.opts.Logf("no session and no client: closing")
				s.Close()
			}
		}
	}
}

// idle reports whether the server has had nothing to do for longer than the limit.
func (s *Server) idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy == 0 && s.mux.Empty() && time.Since(s.lastUsed) > idleLimit
}

// closeIfEmpty ends the server once its last session has ended.
func (s *Server) closeIfEmpty() {
	s.mu.Lock()
	// A gmux on another host that keeps programs here starts more of them: its connection keeps the server.
	had := s.hadWork && len(s.controls) == 0
	s.mu.Unlock()
	if had && s.mux.Empty() {
		s.shutdown(ui.SessionEnded)
	}
}

// Close ends every session, detaches every client and stops listening.
func (s *Server) Close() { s.shutdown(ui.ServerClosed) }

// shutdown closes the server, and tells each client why its program ends.
func (s *Server) shutdown(why ui.Outcome) {
	s.closeOnce.Do(func() {
		// The listener closes first and the signal comes last. A server that says it closed answers nobody.
		if s.ln != nil {
			s.ln.Close()
		}
		defer close(s.done)
		s.mu.Lock()
		for _, a := range s.attached {
			a.client.Close(a.program, why)
		}
		for c := range s.controls {
			c.close()
		}
		keep := s.keep
		s.mu.Unlock()
		s.freeze()
		if keep {
			// The kill saved the state, which names every program left running for the next server.
			s.mux.Release()
		} else {
			s.mux.Close()
			// What is left to save is the ends of programs on hosts out of reach.
			s.save()
		}
		// Ending a session sends the end of each of its remote programs. The links stay until the hosts take them.
		s.hosts.Shutdown(shutdownWait)
		if s.stats != nil {
			s.stats.Close()
		}
		if s.prs != nil {
			s.prs.Close()
		}
	})
}

// Done is closed once the server has closed.
func (s *Server) Done() <-chan struct{} { return s.done }

// handle answers one connection.
func (s *Server) handle(conn *net.UnixConn) {
	defer conn.Close()
	s.mu.Lock()
	s.busy++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy--
		s.lastUsed = time.Now()
		s.mu.Unlock()
	}()

	reader := NewReader(conn)
	var req Request
	if err := reader.Read(&req); err != nil {
		return
	}
	files := reader.Files()
	defer func() {
		for _, file := range files {
			file.Close()
		}
	}()
	if req.Op == OpAttach {
		if s.paused() {
			// The request was accepted as an upgrade began. The client sends it again, to the next server.
			_ = WriteMessage(conn, Response{Exit: ExitRestart})
			return
		}
		s.attach(conn, reader, req, files)
		return
	}
	if req.Op == OpWait {
		// The client sends nothing more, so a read ends when it goes away.
		gone := make(chan struct{})
		go func() {
			var more Request
			_ = reader.Read(&more)
			close(gone)
		}()
		resp, err := s.wait(req, gone)
		if err != nil {
			resp.Error = err.Error()
		}
		_ = WriteMessage(conn, resp)
		return
	}
	if req.Op == OpControl {
		s.control(conn, reader, req.Target)
		return
	}
	resp, err := s.answer(req)
	if err != nil {
		resp.Error = err.Error()
	}
	if req.Op == OpUpgrade && err == nil && !s.pause() {
		// Requests that passed the check together would hand the sessions over twice.
		err = errors.New("an upgrade of this server runs already")
		resp = Response{Error: err.Error()}
	}
	_ = WriteMessage(conn, resp)
	if req.Op == OpKillServer && err == nil {
		s.Close()
	}
	if req.Op == OpUpgrade && err == nil {
		conn.Close()
		_ = s.upgrade(req.Exe)
	}
}

// wind readies the server for its end. keep leaves the programs on other
// hosts running.
func (s *Server) wind(keep bool) {
	s.mu.Lock()
	s.keep = keep
	s.mu.Unlock()
	s.freeze()
	if keep {
		s.save()
	}
}

// answer runs a request that needs no terminal.
func (s *Server) answer(req Request) (Response, error) {
	switch req.Op {
	case OpNew:
		session, err := s.create(req)
		if err != nil {
			return Response{}, err
		}
		return Response{Session: session.Name}, nil
	case OpPanes:
		return s.panes(req.Target)
	case OpList:
		return s.list(req.All), nil
	case OpKillServer:
		s.wind(req.Keep)
		return Response{}, nil
	case OpVersion:
		return Response{Output: s.opts.Version}, nil
	case OpShield:
		score, _, ok := pty.Score()
		if !ok {
			return Response{}, errors.New("this system has no out-of-memory killer to keep off the server")
		}
		return Response{Output: strconv.Itoa(os.Getpid()) + " " + strconv.Itoa(score)}, nil
	case OpUpgrade:
		return Response{}, checkUpgrade(req.Exe)
	case OpHosts:
		return Response{Output: strings.Join(s.hosts.List(), "\n")}, nil
	case OpConnect:
		return Response{}, s.hosts.Connect(req.Target)
	case OpDisconnect:
		return Response{}, s.hosts.Disconnect(req.Target)
	case OpRemoteSessions:
		names, err := s.hosts.Sessions(req.Host)
		return Response{Output: strings.Join(names, "\n")}, err
	case OpMirrorAll:
		made, err := s.hosts.MirrorAll(s.mux, req.Host)
		names := make([]string, 0, len(made))
		for _, session := range made {
			if info, ok := s.mux.Info(session); ok {
				names = append(names, info.Name)
			}
		}
		if len(made) > 0 {
			s.mu.Lock()
			s.hadWork = true
			s.mu.Unlock()
		}
		return Response{Output: strings.Join(names, "\n")}, err
	case OpMirror:
		session, err := s.sessionFor(Request{Host: req.Host, Target: req.Target})
		if err != nil {
			return Response{}, err
		}
		return Response{Session: session.Name}, nil
	case OpPaneState:
		return s.paneState(req)
	}
	if req.Op == OpCapture || req.Op == OpSendKeys {
		return s.onPane(req)
	}
	if req.Op == OpCapture || req.Op == OpSendKeys {
		return s.onPane(req)
	}
	session, err := s.mux.Find(req.Target)
	if err != nil {
		return Response{}, err
	}
	resp := Response{Session: session.Name}
	switch req.Op {
	case OpKillSession:
		// A session that shows a session of a host only leaves that one: it keeps running there, and its host stays.
		s.mux.KillSession(session)
	case OpRename:
		err = s.mux.RenameSession(session, req.Name)
	case OpFloat:
		err = s.mux.FloatPane(session, mux.Spawn{Command: req.Command, Dir: req.Dir, Host: req.Host})
	case OpMove, OpShare:
		err = s.move(session, req)
	default:
		err = fmt.Errorf("unknown request %q", req.Op)
	}
	return resp, err
}

// paneState takes what the program of a pane says it does, and answers with the pane's status.
func (s *Server) paneState(req Request) (Response, error) {
	pane, _, err := s.mux.FindPane(req.Target)
	if err != nil {
		return Response{}, err
	}
	if req.Status != "" {
		status, ok := mux.ParseStatus(req.Status)
		if !ok {
			return Response{}, fmt.Errorf("%q is no status: say idle, working, waiting or asking", req.Status)
		}
		s.mux.Say(pane, mux.Report{Status: status, Hold: req.Hold, Stamp: req.Stamp, Note: req.Note})
	}
	status, _ := pane.Status()
	return Response{Output: status.String()}, nil
}

// move moves the pane in focus of a session where a request says, or shows it there too for OpShare.
func (s *Server) move(from *mux.Session, req Request) error {
	to := from
	if req.To != "" {
		var err error
		if to, err = s.mux.Find(req.To); err != nil {
			return err
		}
	}
	pane := s.mux.ActivePane(from)
	if pane == nil {
		return fmt.Errorf("session %s has ended", from.Name)
	}
	if req.Op == OpShare {
		return s.mux.SharePane(pane, to, req.Window-1)
	}
	return s.mux.MovePane(pane, to, req.Window-1)
}

// create starts a session for a request.
func (s *Server) create(req Request) (*mux.Session, error) {
	session, err := s.mux.NewSession(mux.SessionOptions{
		Name: req.Name, Env: req.Env, Cols: req.Cols, Rows: req.Rows,
		Spawn: mux.Spawn{Command: req.Command, Dir: req.Dir, Host: req.Host},
	})
	if err == nil {
		s.mu.Lock()
		s.hadWork = true
		s.mu.Unlock()
		// A program that ends at once can end its session before this. That end found no work and closed nothing.
		go s.closeIfEmpty()
	}
	return session, err
}

// onPane types into the pane a request names, or reads it.
func (s *Server) onPane(req Request) (Response, error) {
	pane, session, err := s.mux.FindPane(req.Target)
	if err != nil {
		return Response{}, err
	}
	resp := Response{Session: session.Name, Pane: pane.ID}
	if req.Op == OpSendKeys {
		return resp, s.sendKeys(pane, req)
	}
	resp.Output = pane.CaptureHistory(req.History)
	return resp, nil
}

// keyNames are the spellings of keys that tmux users type, mapped to this program's own.
var keyNames = map[string]string{
	"escape": "esc", "bspace": "backspace", "pageup": "pgup", "pagedown": "pgdown", "ppage": "pgup",
	"npage": "pgdown", "dc": "delete", "ic": "insert", "btab": "shift+tab",
}

// parseKey reads a key by name: this program's spelling, or tmux's. ok is false for anything else, which is then
// sent as text.
func parseKey(name string) (input.Key, bool) {
	base, mods := strings.ToLower(name), ""
	for cut := true; cut; {
		cut = false
		for from, to := range modNames {
			if rest, ok := strings.CutPrefix(base, from); ok && rest != "" {
				base, mods, cut = rest, mods+to, true
			}
		}
	}
	if known, ok := keyNames[base]; ok {
		base = known
	}
	key := input.ParseKey(mods + base)
	runes := len([]rune(base))
	// A name longer than one character is a key only when it is one of the keys that have a name.
	named := runes > 1 && (key.Code > unicode.MaxRune || key.Code <= ' ' || key.Code == input.KeyBackspace)
	if named || (mods != "" && runes == 1) {
		return key, true
	}
	return input.Key{}, false
}

// modNames are the spellings of a held modifier, tmux's and this program's, mapped to this program's.
var modNames = map[string]string{
	"c-": "ctrl+", "m-": "alt+", "s-": "shift+", "ctrl+": "ctrl+", "alt+": "alt+", "shift+": "shift+",
}

// sendKeys types keys into a session's active pane, as if a client had.
func (s *Server) sendKeys(pane *mux.Pane, req Request) error {
	for _, name := range req.Keys {
		if key, ok := parseKey(name); ok && !req.Literal {
			pane.Key(key)
			continue
		}
		pane.Type(keys.Paste(name, keys.Modes{}))
	}
	return nil
}
