package ui

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/vt"
	"github.com/wow-look-at-my/tml/cell"
)

// fakeHosts is the hosts of a server, as the multiplexer and a client see them. Its programs run nowhere.
type fakeHosts struct {
	mu        sync.Mutex
	spawned   []string
	remotes   []*fakeRemote
	connected []string
	mirrored  []string
	// names is the hosts a user can pick from, for a test that wants its own.
	names []string
	// named is the hosts the user named, by name.
	named map[string]hosts.Host
	// up is the hosts whose link is up, and asked the hosts that were asked for their sessions.
	up    []string
	asked []string
	// risks are the hosts whose gmux said that something can end it, and commands what each program started with.
	risks    []hosts.Risk
	commands [][]string
	// shown is the mirrors made for each host, and disconnected the hosts that were disconnected.
	shown        map[string][]fakeMirror
	disconnected []string
}

func (f *fakeHosts) Risks() []hosts.Risk {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.risks
}

func (f *fakeHosts) Up() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.up
}

func (f *fakeHosts) Entry(name string) (hosts.Host, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.named[name]
	return h, ok
}

func (f *fakeHosts) Put(h hosts.Host) error {
	if err := h.Check(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.named == nil {
		f.named = map[string]hosts.Host{}
	}
	f.named[h.Name] = h
	return nil
}

func (f *fakeHosts) Forget(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.named[name]; !ok {
		return errors.New("no host is named " + name)
	}
	delete(f.named, name)
	return nil
}

func (f *fakeHosts) Spawn(host string, spawn mux.RemoteSpawn, sink mux.Sink) (mux.Backend, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := &fakeRemote{host: host, sink: sink, done: make(chan struct{})}
	f.spawned = append(f.spawned, host)
	f.commands = append(f.commands, spawn.Command)
	f.remotes = append(f.remotes, r)
	return r, nil
}

func (f *fakeHosts) Adopt(host, _ string, spawn mux.RemoteSpawn, sink mux.Sink) (mux.Backend, error) {
	return f.Spawn(host, spawn, sink)
}

func (f *fakeHosts) Names() []string {
	if f.names != nil {
		return f.names
	}
	return []string{"web", "db"}
}

func (f *fakeHosts) Describe(name string) string { return name + " · ssh " + name + " · tmux 3.2a" }

func (f *fakeHosts) Connect(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected = append(f.connected, name)
	return nil
}

// Disconnect closes each session that shows a session of the host, as the manager does.
func (f *fakeHosts) Disconnect(name string) error {
	f.mu.Lock()
	f.disconnected = append(f.disconnected, name)
	shown := f.shown[name]
	delete(f.shown, name)
	f.mu.Unlock()
	for _, m := range shown {
		m.mx.KillSession(m.session)
	}
	return nil
}

// left is the hosts that were disconnected, in order.
func (f *fakeHosts) left() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.disconnected...)
}

func (f *fakeHosts) Sessions(name string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, name)
	return []string{"work", "logs"}, nil
}

func (f *fakeHosts) wasAsked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

func (f *fakeHosts) Mirror(mx *mux.Mux, name, target string) (*mux.Session, error) {
	f.mu.Lock()
	f.mirrored = append(f.mirrored, name+"/"+target)
	f.mu.Unlock()
	backend := func(sink mux.Sink) *fakeRemote { return &fakeRemote{host: name, sink: sink, done: make(chan struct{})} }
	s, err := mx.NewMirror(mux.Mirror{
		Name: target, Host: name, Target: target, Authority: farTmux{},
		NewPane: func(_ int, sink mux.Sink) (mux.Backend, error) { return backend(sink), nil },
		Waiting: func(sink mux.Sink) mux.Backend { return backend(sink) },
	})
	if err == nil {
		f.mu.Lock()
		if f.shown == nil {
			f.shown = map[string][]fakeMirror{}
		}
		f.shown[name] = append(f.shown[name], fakeMirror{mx: mx, session: s})
		f.mu.Unlock()
	}
	return s, err
}

// fakeMirror is a session that shows a session of a host, and the multiplexer it is in.
type fakeMirror struct {
	mx      *mux.Mux
	session *mux.Session
}

func (f *fakeHosts) MirrorAll(mx *mux.Mux, name string) ([]*mux.Session, error) {
	names, _ := f.Sessions(name)
	var made []*mux.Session
	for _, target := range names {
		s, err := f.Mirror(mx, name, target)
		if err != nil {
			return made, err
		}
		made = append(made, s)
	}
	return made, nil
}

func (f *fakeHosts) mirrors() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.mirrored...)
}

// farTmux is the tmux of a mirror's host. It takes every change and reports none.
type farTmux struct{}

func (farTmux) Split(string, layout.Dir)    {}
func (farTmux) NewWindow()                  {}
func (farTmux) SelectWindow(string)         {}
func (farTmux) SelectPane(string)           {}
func (farTmux) Zoom(string)                 {}
func (farTmux) Swap(string, string)         {}
func (farTmux) Layout(string, layout.Cell)  {}
func (farTmux) SwapWindows(string, string)  {}
func (farTmux) RenameWindow(string, string) {}
func (farTmux) Size(int, int)               {}
func (farTmux) Detach()                     {}

func (f *fakeHosts) last() *fakeRemote {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.remotes[len(f.remotes)-1]
}

// fakeRemote is a program on a host. The test says what its link does.
type fakeRemote struct {
	host string
	sink mux.Sink
	done chan struct{}
	once sync.Once

	mu    sync.Mutex
	typed []byte
}

func (r *fakeRemote) Write(b []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.typed = append(r.typed, b...)
	return nil
}

func (r *fakeRemote) Resize(int, int)       {}
func (r *fakeRemote) Close()                { r.once.Do(func() { close(r.done) }) }
func (r *fakeRemote) Release()              { r.Close() }
func (r *fakeRemote) Done() <-chan struct{} { return r.done }
func (r *fakeRemote) Exit() (int, string)   { return 0, "" }
func (r *fakeRemote) Process() mux.Process  { return mux.Process{Name: "sh"} }
func (r *fakeRemote) Host() string          { return r.host }
func (r *fakeRemote) Key() string           { return "k" }
func (r *fakeRemote) Answers() bool         { return false }
func (r *fakeRemote) received() string      { r.mu.Lock(); defer r.mu.Unlock(); return string(r.typed) }

// fakeConsole is the terminal of a connection.
type fakeConsole struct {
	mu     sync.Mutex
	screen *vt.Screen
	typed  []byte
}

func newConsole(text string) *fakeConsole {
	c := &fakeConsole{screen: vt.New(80, 12, vt.Options{})}
	c.screen.Write([]byte(text))
	return c
}

func (c *fakeConsole) Draw(fn func(mux.Frame)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(mux.Frame{Screen: c.screen})
}

func (c *fakeConsole) Input(b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.typed = append(c.typed, b...)
}

func (c *fakeConsole) received() string { c.mu.Lock(); defer c.mu.Unlock(); return string(c.typed) }

// remoteRig is a rig whose active window holds one pane on host web, with the remote program's screen given.
func remoteRig(t *testing.T) (*rig, *fakeHosts, *fakeRemote) {
	t.Helper()
	hosts := &fakeHosts{}
	r := newRigOn(t, 80, 12, mux.Config{Hosts: hosts}, hosts)
	require.NoError(t, r.mux.NewWindow(r.session, mux.Spawn{Host: "web"}))
	remote := hosts.last()
	remote.sink.Output([]byte("remote$ "))
	remote.sink.Link(mux.LinkInfo{Host: "web", State: mux.LinkUp, Since: r.now})
	r.shows("remote$")
	return r, hosts, remote
}

func TestAPaneOnAHostShowsTheHostOnTheBars(t *testing.T) {
	r, _, _ := remoteRig(t)
	windows, _ := r.bars()
	assert.Contains(t, windows, "2:web ×", "a window named after its host does not name it twice")
	// The server reads which program runs in each pane every second.
	r.mux.Refresh()
	windows, info := r.bars()
	assert.Contains(t, windows, "2:sh@web")
	assert.Contains(t, info, "@web")
	tip, _ := r.tooltip(idHost)
	assert.Equal(t, "web · ssh web · tmux 3.2a. Click for what you can do with it", tip)
}

func TestAPaneOutOfReachKeepsItsScreenUnderANote(t *testing.T) {
	r, _, remote := remoteRig(t)
	remote.sink.Link(mux.LinkInfo{Host: "web", State: mux.LinkStale, Since: r.now.Add(-42 * time.Second), Message: "retrying"})
	window := strings.Join(r.window(), "\n")
	assert.Contains(t, window, "web · down 0:42 · retrying")
	assert.Contains(t, window, "remote$", "the last screen stays")
	_, info := r.bars()
	assert.Contains(t, info, "@web down 0:42")

	assert.True(t, r.frame().At(0, topRows).Style.Has(cell.Faint), "the program's screen draws faint")

	r.now = r.now.Add(time.Hour)
	assert.Contains(t, strings.Join(r.window(), "\n"), "down 1:00:42")
}

func TestAPaneWhoseHostWaitsShowsTheConsoleAndTakesTheKeys(t *testing.T) {
	r, _, remote := remoteRig(t)
	console := newConsole("user@web's password: ")
	remote.sink.Link(mux.LinkInfo{Host: "web", State: mux.LinkWaiting, Prompt: true, Since: r.now, Console: console})
	window := strings.Join(r.window(), "\n")
	assert.Contains(t, window, "web · sign in")
	assert.Contains(t, window, "user@web's password:")
	assert.Contains(t, window, "what you type goes to the connection")
	assert.NotContains(t, window, "remote$", "the console takes the pane's place")
	_, info := r.bars()
	assert.Contains(t, info, "@web sign in")
	assert.NotContains(t, info, "waits for you")

	r.keys("h", "u", "n", "t", "e", "r", "2", "enter")
	assert.Equal(t, "hunter2\r", console.received())
	assert.Empty(t, remote.received(), "keys for the console never reach the program")

	// A failed sign-in is a host that is down: the link tries again by itself.
	remote.sink.Link(mux.LinkInfo{Host: "web", State: mux.LinkStale, Since: r.now, Console: console, Message: "Permission denied"})
	window = strings.Join(r.window(), "\n")
	assert.Contains(t, window, "web · down 0:00 · Permission denied")
	_, info = r.bars()
	assert.Contains(t, info, "@web down 0:00")
	assert.NotContains(t, info, "waits for you")

	// A link the user stopped waits for enter.
	remote.sink.Link(mux.LinkInfo{Host: "web", State: mux.LinkWaiting, Since: r.now, Console: console, Message: "disconnected"})
	window = strings.Join(r.window(), "\n")
	assert.Contains(t, window, "web · disconnected")
	assert.Contains(t, window, "enter connects again")
	_, info = r.bars()
	assert.Contains(t, info, "@web disconnected")

	remote.sink.Link(mux.LinkInfo{Host: "web", State: mux.LinkUp, Since: r.now})
	r.keys("x")
	r.eventually(func() bool { return remote.received() == "x" }, "keys go to the program again once the link is up")
}

// A window or a pane on a host is made from a session of the host. The menus hold no line that picks a host
// for each thing they make.
func TestTheMenusHoldOneLineForAThingAndTheHostMenuIsShort(t *testing.T) {
	hosts := &fakeHosts{}
	r := newRigOn(t, 80, 24, mux.Config{Hosts: hosts}, hosts)
	for _, line := range []string{"Window", "Pane", "Tab", "Session"} {
		r.clickOn(idMainMenu)
		r.pick(line)
		for _, label := range r.menuLabels() {
			assert.NotContains(t, label, " on host", "the menu of %s", line)
		}
		r.keys("esc")
	}
	r.clickOn(idMainMenu)
	r.pick("Hosts")
	r.pick(hosts.Describe("web"))
	assert.Equal(t, []string{"Connect", "Disconnect", "New session on web", "Settings of web…"}, r.menuLabels())
}

func TestConnectInTheHostMenuShowsTheSessionsOfTheHost(t *testing.T) {
	r, hosts, _ := remoteRig(t)
	r.clickOn(idHost)
	r.pick("Connect")
	r.eventually(func() bool { return len(hosts.mirrors()) == 2 }, "the sessions of the host are shown")
	assert.Equal(t, []string{"web"}, hosts.wasAsked())
}

// menuLabels is the lines of the open menu: of the submenu that opened last, when one is open.
func (r *rig) menuLabels() []string {
	r.t.Helper()
	require.NotNil(r.t, r.client.menu, "no menu is open")
	var labels []string
	for _, item := range r.client.menu.Items(r.client.menu.Depth() - 1) {
		labels = append(labels, item.Label)
	}
	return labels
}

func indexOf(items []string, want string) int {
	for i, item := range items {
		if item == want {
			return i
		}
	}
	return -1
}
