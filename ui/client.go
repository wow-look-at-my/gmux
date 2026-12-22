// Package ui is what one attached terminal shows and does. The tml view, the status bars, and the keys and the
// pointer that drive a session.
package ui

import (
	"embed"
	"io/fs"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/keys"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/prs"
	"github.com/wow-look-at-my/go-tmux/stats"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/widget"
)

//go:embed assets
var assets embed.FS

// The bars of a session of this machine: the group row and the window row
// over the window area, and the information row under it.
const (
	topRows    = 2
	bottomRows = 1
	barRows    = topRows + bottomRows
)

// minFrame is the least time between frames that pane output asks for. Input never waits. Every other change waits
// settleTime.
const minFrame = 8 * time.Millisecond

// Stats is where a client reads the host's load from.
type Stats interface {
	Bar() stats.Bar
	Detail() []stats.Row
}

// PRs is where a client reads the pull request of a directory's branch from.
type PRs interface {
	For(dir string) (prs.PR, bool)
}

// Options are what a client is built from.
type Options struct {
	Mux     *mux.Mux
	Session *mux.Session
	// ID tells this client's size from the other clients of its session.
	ID int
	// Stats is nil on a host that offers none.
	Stats Stats
	// PRs is nil on a server that asks GitHub nothing.
	PRs PRs
	// Hosts is nil on a server that reaches no other host.
	Hosts Hosts
	// StopServer ends the server, and with it every session. keepRemote leaves the programs on other hosts running.
	StopServer func(keepRemote bool)
	// Shield is the command that has root keep the out-of-memory killer of Linux off the server.
	Shield func() []string
	// Risk says what can end the server and every session at once. It is empty when nothing can.
	Risk func() string
	// Light draws the bars for a terminal with a light background.
	Light bool
	// FixedTheme keeps the bars as Light says. Without it they follow the colour scheme the terminal reports.
	FixedTheme bool
	// Now is the clock, replaced in a test.
	Now func() time.Time
	// Pictures is set for a terminal that draws the pictures of the kitty graphics protocol in placeholder cells.
	Pictures bool
}

// Outcome is why a client's program ended.
type Outcome int

const (
	// Detached is the user leaving the session running.
	Detached Outcome = iota
	// SessionEnded is the last program of the session exiting.
	SessionEnded
	// ServerClosed is the server shutting down.
	ServerClosed
	// ServerRestarts is the server replacing itself with another gmux. The sessions stay.
	ServerRestarts
)

// Client is one attached terminal. Its methods run on its program's goroutine, except where noted.
type Client struct {
	mux     *mux.Mux
	session *mux.Session
	// lit is true on every other second. A cell that asks for the user draws its lit look then.
	lit    bool
	id     int
	stats  Stats
	prs    PRs
	hosts  Hosts
	now    func() time.Time
	view   *tml.View
	window *panes
	// dark is the half of the theme the view was loaded with, and fixed keeps it.
	dark, fixed bool
	// focus is whether the terminal's window has the focus.
	focus bool
	out   outer
	pics  pictures
	// pointed is the pane the mouse pointer is over, or nil.
	pointed    *mux.Pane
	setPointer func(p *tml.Program, shape string)

	width, height int
	// lastInput is when the client last told the multiplexer of input.
	lastInput time.Time
	outcome   Outcome
	quitting  bool

	// prefix is set between the prefix key and the key it applies to.
	prefix      bool
	cancelArmed func()
	// hover is the id of the bar element under the pointer.
	hover string
	// anchorX and anchorY are the cell under the bar element whose action runs now, while anchored is set.
	anchorX, anchorY int
	anchored         bool
	// menu is the open menu and the submenus open from it, or nil.
	menu *tml.Cascade
	// lastOn is the session of each host that this client showed last, by its id.
	lastOn map[string]int
	// listed is the sessions of the last frame, in the order of the group row. A session that ended is still in it.
	listed []mux.SessionInfo
	// remote is the sessions of each host that is up, as the host last listed them.
	remote map[string][]string
	// remoteMenu is the open menu that lists the sessions of other hosts, and reopen opens it again with fresh lines.
	remoteMenu *tml.Cascade
	reopen     func()
	// cancelRest drops the wait that restMenu started, or is nil.
	cancelRest func()
	ask        *prompt
	form       *hostForm
	stopServer func(keepRemote bool)
	shield     func() []string
	risk       func() string
	help       bool
	note       string
	// log is what the client said, the oldest first. The information row shows the last, and a click lists them.
	log []logged
	// logList is the open list of the log, logFilter the text its lines hold, and logAt where it opened.
	logList   *tml.Cascade
	logFilter string
	logAt     spot
	// noteUntil is when the note leaves the bar.
	noteUntil time.Time
	// statsOpen is set while the host's readings show in detail over the window.
	statsOpen bool
	longClock bool
	// autoNext is set while an answer to a pane that waits takes the client on to the next such pane.
	autoNext bool
	// clip is the text copied last, which the middle button pastes.
	clip string
	// clipAsks are the questions about the clipboard that the terminal was asked for a pane, oldest first.
	clipAsks []clipAsked
	drag     drag
	click    clickTracker

	paceMu  sync.Mutex
	pending bool
	last    time.Time
	stop    func()
	// changing is set while a frame for a change of the structure waits.
	changing bool

	// settle is the wait of steady.go, zero for none.
	settle time.Duration
	// faces is what the cells of this frame show, and facesBefore those of the frame before it.
	faces, facesBefore map[string]steadied
	// touched is set from this client's own input to the frame after it.
	touched bool
	// wake asks the program for a frame, from any goroutine. It is nil before Start.
	wake func()
}

// New loads the view for a client of a session.
func New(opts Options) (*Client, error) {
	c := &Client{
		mux: opts.Mux, session: opts.Session, id: opts.ID, stats: opts.Stats, prs: opts.PRs, hosts: opts.Hosts, now: opts.Now,
		fixed: opts.FixedTheme, focus: true, stopServer: opts.StopServer, shield: opts.Shield, risk: opts.Risk,
		// The program asks for these key reports as it takes the terminal.
		out:  outer{keyboard: keys.Outer(0)},
		pics: pictures{on: opts.Pictures},

		settle: settleTime,
	}
	if c.now == nil {
		c.now = time.Now
	}
	c.setPointer = func(p *tml.Program, shape string) { p.SetPointer(shape) }
	c.window = newPanes(c)
	return c, c.load(!opts.Light)
}

// load loads the view with the dark or the light half of the theme.
func (c *Client) load(dark bool) error {
	files, err := fs.Sub(assets, "assets")
	if err != nil {
		return err
	}
	registry := widget.NewRegistry().Bind("Panes", c.window).Bind("Hit", hit{})
	view, err := tml.Load(files, "screen.tml", tml.Options{Dark: dark, Widgets: registry})
	if err != nil {
		return err
	}
	if err := c.window.setTheme(view.Theme()); err != nil {
		return err
	}
	c.view, c.dark = view, dark
	return nil
}

// View is the document the client draws.
func (c *Client) View() *tml.View { return c.view }

// Outcome is why the program ended. It is valid once the program has.
func (c *Client) Outcome() Outcome { return c.outcome }

// Session is the session the client shows now.
func (c *Client) Session() *mux.Session { return c.session }

// The messages a client's program receives from outside its own terminal.
type (
	// frameMsg asks for a repaint, with nothing else to say.
	frameMsg struct{}
	// tickMsg is the second passing: the clock and the host's load move.
	tickMsg struct{}
	// endedMsg is a session ending.
	endedMsg struct{ session *mux.Session }
	// clipboardMsg is a program in a pane setting the clipboard.
	clipboardMsg struct{ text string }
	// clipAskMsg is a program in a pane asking what the clipboard holds.
	clipAskMsg struct{ pane *mux.Pane }
	// disarmMsg ends the time a repeatable key may follow the prefix without it.
	disarmMsg struct{}
	// closeMsg is the server ending the client, and why.
	closeMsg struct{ why Outcome }
	// bellMsg is a program in a pane of any session ringing the bell.
	bellMsg struct{}
	// notifyMsg is a program in a pane asking for a notification.
	notifyMsg struct {
		pane        *mux.Pane
		title, body string
	}
)

// Start ties the client to its program: the session's events reach the program from here on. The function it
// returns unties them.
func (c *Client) Start(p *tml.Program) (stop func()) {
	c.wake = func() { p.Send(frameMsg{}) }
	unwatch := c.mux.Watch(func(event mux.Event) {
		switch event.Kind {
		case mux.Dirty:
			if event.Session == c.shown() {
				c.pace(p)
			}
		case mux.Changed:
			c.changed(p)
		case mux.Ended:
			p.Send(endedMsg{session: event.Session})
		case mux.Clipboard:
			if event.Session == c.shown() {
				p.Send(clipboardMsg{text: event.Text})
			}
		case mux.ClipboardAsk:
			if event.Session == c.shown() {
				p.Send(clipAskMsg{pane: event.Pane})
			}
		case mux.Bell:
			// A bell in any session rings the terminal. The bars show where it rang.
			p.Send(bellMsg{})
		case mux.Notify:
			// A notification is for whoever is not looking, so the session it came from does not matter.
			p.Send(notifyMsg{pane: event.Pane, title: event.Title, body: event.Text})
		}
	})
	cancelTick := p.Every(time.Second, tickMsg{})
	p.RequestColors(palette()...)
	c.stop = func() {
		unwatch()
		cancelTick()
		c.leave()
	}
	return c.stop
}

// leave takes this client's size, and its focus, out of its session.
func (c *Client) leave() {
	c.mux.Detach(c.shown(), c.id)
	c.unfocus()
}

// Wake asks the program for a frame, which is also when it reads its terminal's size again.
func (c *Client) Wake(p *tml.Program) { p.Send(frameMsg{}) }

// Close ends the program from outside it, with the reason to report. It is safe from any goroutine.
func (c *Client) Close(p *tml.Program, why Outcome) { p.Send(closeMsg{why: why}) }

// shown is the session on screen, read from a goroutine that is not the program's.
func (c *Client) shown() *mux.Session {
	c.paceMu.Lock()
	defer c.paceMu.Unlock()
	return c.session
}

// show moves the client to another session.
func (c *Client) show(s *mux.Session) {
	old := c.session
	c.paceMu.Lock()
	c.session = s
	c.paceMu.Unlock()
	c.mux.Detach(old, c.id)
	if c.lastOn == nil {
		c.lastOn = map[string]int{}
	}
	c.lastOn[c.shownHost()] = s.ID
	c.attach()
}

// attach tells the session how much room this client has for its windows.
func (c *Client) attach() {
	if c.width > 0 && c.height > c.bars() {
		c.mux.Attach(c.session, c.id, c.width, c.height-c.bars())
	}
}

// inputEvery is the least time between reports of input to the multiplexer.
const inputEvery = time.Second

// input tells the session that this client's user typed or used the pointer,
// so this client sizes the session again.
func (c *Client) input() {
	now := c.now()
	if now.Sub(c.lastInput) < inputEvery {
		return
	}
	c.lastInput = now
	c.mux.Input(c.session, c.id)
}

// pace asks the program for a frame, and holds a burst of pane output to one frame per minFrame. It runs on the
// goroutine of whatever pane drew.
func (c *Client) pace(p *tml.Program) {
	c.paceMu.Lock()
	if c.pending {
		c.paceMu.Unlock()
		return
	}
	c.pending = true
	wait := minFrame - time.Since(c.last)
	c.paceMu.Unlock()
	fire := func() {
		c.paceMu.Lock()
		c.pending = false
		c.last = time.Now()
		c.paceMu.Unlock()
		p.Send(frameMsg{})
	}
	if wait <= 0 {
		fire()
		return
	}
	time.AfterFunc(wait, fire)
}

// overlay names what is drawn over the window, which takes the keys: the menu, the prompt, the help, or nothing.
func (c *Client) overlay() string {
	switch {
	case c.ask != nil:
		return "prompt"
	case c.form != nil:
		return "form"
	case c.menu != nil:
		return "menu"
	case c.help:
		return "help"
	}
	return ""
}

// say puts a short note on the bar for a moment.
func (c *Client) say(p *tml.Program, text string) {
	c.note = text
	c.log = append(c.log, logged{at: c.now(), text: text})
	if extra := len(c.log) - logMax; extra > 0 {
		c.log = append(c.log[:0:0], c.log[extra:]...)
	}
	c.noteUntil = c.now().Add(noteTime)
	p.After(noteTime, frameMsg{})
}

// noteTime is how long a note stays on the bar.
const noteTime = 2 * time.Second

// quit ends the program with a reason.
func (c *Client) quit(p *tml.Program, why Outcome) {
	// The first reason stands: a server that closes because its last session ended says both things.
	if c.quitting {
		return
	}
	c.quitting = true
	c.outcome = why
	// The terminal keeps a picture past the program that sent it, so they go while the program still writes.
	c.dropPictures()
	c.leave()
	if c.stop != nil {
		c.stop()
	}
	p.Quit()
}
