// hosts.go holds what a client shows and does about the hosts that run its programs: the host cell of the
// information row. The menu of a host, and the list a new pane's host is picked from.

package ui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/sema"
)

// Hosts is what a client asks of the hosts that run programs for its server.
type Hosts interface {
	// Names are the hosts a user can pick from.
	Names() []string
	// Up names the hosts whose link is up, sorted.
	Up() []string
	// Describe is one line about a host, for its tooltip.
	Describe(name string) string
	Connect(name string) error
	Disconnect(name string) error
	// Sessions lists the sessions on a host. It waits for the host.
	Sessions(name string) ([]string, error)
	// Mirror shows a session of a host in a new session of a multiplexer. It does not wait.
	Mirror(mx *mux.Mux, name, target string) (*mux.Session, error)
	// MirrorAll shows each session of a host that no session shows yet. It waits for the host.
	MirrorAll(mx *mux.Mux, name string) ([]*mux.Session, error)
	// Entry is a host as the user named it. ok is false for a name nobody registered.
	Entry(name string) (h hosts.Host, ok bool)
	// Put names a host, or replaces the host of that name.
	Put(h hosts.Host) error
	// Forget takes a host out of the hosts the user named. Its programs keep running there.
	Forget(name string) error
	// Risks are the hosts whose gmux server something can end with all its sessions.
	Risks() []hosts.Risk
}

// idHost is the id of the host cell on the information row.
const idHost = "host"

// hostProps adds the host cell of the pane in focus. A pane on this machine has none.
func (c *Client) hostProps(props tml.Props, p mux.PaneInfo) {
	if p.Host == "" {
		return
	}
	label, look := "@"+p.Host, c.look(idHost, "chip")
	switch p.Link {
	case mux.LinkStarting:
		label, look = label+" connecting", "chip.linkDown"
	case mux.LinkStale:
		label, look = label+" down "+elapsed(c.now().Sub(p.Since)), "chip.linkDown"
	case mux.LinkWaiting:
		if p.Prompt {
			label, look = label+" sign in", "chip.linkAsk"
		} else {
			label, look = label+" disconnected", "chip.linkDown"
		}
	}
	tip := "The host the pane's program runs on"
	if c.hosts != nil {
		tip = c.hosts.Describe(p.Host)
	}
	props["host"] = sema.StringValue(label)
	props["hostLook"] = sema.StringValue(look)
	props["hostTip"] = sema.StringValue(tip + ". Click for what you can do with it")
}

// hostMenu is what can be done with a host, opened from the host cell.
func (c *Client) hostMenu(name string, where spot) {
	if name == "" {
		return
	}
	c.openMenu("@"+name, where, c.hostItems(name))
}

// hostItems are what can be done with one host: reach it, start a session there, and change its settings. A window
// or a pane on the host is made from a session of the host, as on this machine.
func (c *Client) hostItems(name string) []menuItem {
	if c.hosts == nil {
		return nil
	}
	items := []menuItem{
		item("Connect", "host-open:"+name),
		item("Disconnect", "host-disconnect:"+name),
		item("New session on "+name, "new-session-on:"+name),
		item("Settings of "+name+"…", "host-form:"+name),
	}
	if _, named := c.hosts.Entry(name); named {
		items = append(items, item("Forget "+name, "host-forget:"+name))
	}
	return items
}

// mirroredMsg is the sessions that show a host's sessions, made while the program ran on.
type mirroredMsg struct {
	host string
	made []*mux.Session
	err  error
}

// openHost reaches a host and shows every session it has. The answer comes back as a message.
func (c *Client) openHost(p *tml.Program, host string) {
	c.say(p, "asking "+host+" for its sessions")
	go func() {
		made, err := c.hosts.MirrorAll(c.mux, host)
		p.Send(mirroredMsg{host: host, made: made, err: err})
	}()
}

// mirrored shows the first of a host's sessions. A host with no session that is new here shows the session that
// is on it already, and a host with none gets one. So a connect always ends on the host.
func (c *Client) mirrored(p *tml.Program, msg mirroredMsg) {
	if len(msg.made) > 0 {
		c.show(msg.made[0])
	}
	if !c.report(p, msg.err) {
		return
	}
	if len(msg.made) > 0 {
		c.say(p, "showing "+strconv.Itoa(len(msg.made))+" more of the sessions of "+msg.host)
		return
	}
	if s := c.sessionOn(msg.host); s != nil {
		c.show(s)
		c.say(p, "every session of "+msg.host+" is on the bars already")
		return
	}
	c.newSessionOn(p, msg.host)
}

// sessionOn is a session that shows a session of a host or runs a program there. It is nil when there is none.
func (c *Client) sessionOn(host string) *mux.Session {
	for _, info := range c.mux.List() {
		on := info.Host == host
		for _, w := range info.Windows {
			on = on || slices.Contains(w.Hosts, host)
		}
		if !on {
			continue
		}
		if s, err := c.mux.Find(info.Name); err == nil {
			return s
		}
	}
	return nil
}

// actHost runs an action about hosts. It reports whether the action was one.
func (c *Client) actHost(p *tml.Program, name, arg string, where spot) bool {
	switch name {
	case "host-menu":
		// The host cell names no host: it is the host of the pane in focus.
		if arg != "" {
			c.hostMenu(arg, where)
		} else if pane := c.mux.ActivePane(c.session); pane != nil {
			c.hostMenu(pane.Info().Host, where)
		}
	case "hosts":
		c.hostsMenu(where)
	case "host-form":
		c.openHostForm(arg)
	case "host-forget":
		if c.hosts != nil && c.report(p, c.hosts.Forget(arg)) {
			c.say(p, "forgot the host "+arg+", and its programs run on")
		}
	case "new-session-on":
		c.newSessionOn(p, arg)
	case "host-open":
		if c.hosts == nil {
			break
		}
		if arg == "" {
			c.openPrompt("connect to: a host or an ssh destination", "", func(p *tml.Program, value string) {
				if value != "" {
					c.openHost(p, value)
				}
			})
			break
		}
		c.openHost(p, arg)
	case "mirror":
		host, target, _ := strings.Cut(arg, "\t")
		if c.hosts != nil {
			s, err := c.hosts.Mirror(c.mux, host, target)
			if c.report(p, err) {
				c.show(s)
			}
		}
	case "host-disconnect":
		if c.hosts != nil && c.report(p, c.hosts.Disconnect(arg)) {
			c.say(p, "disconnected from "+arg)
		}
	default:
		return false
	}
	return true
}
