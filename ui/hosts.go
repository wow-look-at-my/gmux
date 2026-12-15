// hosts.go holds what a client shows and does about the hosts that run its programs: the host cell of the
// information row. The menu of a host, and the list a new pane's host is picked from.

package ui

import (
	"slices"
	"strings"

	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/layout"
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
}

// remoteSessionsMsg is a host's list of its sessions, which came back while the program ran on.
type remoteSessionsMsg struct {
	host  string
	names []string
	err   error
}

// idHost is the id of the host cell on the information row.
const idHost = "host"

// The verbs that make a pane on a host the user picks.
var spawnVerbs = map[string]string{
	"new-window":  "New window on",
	"new-tab":     "New tab on",
	"split-right": "Split right on",
	"split-down":  "Split down on",
	"float":       "Float a new pane on",
	"new-session": "New session on",
}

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

// hostItems are what can be done with one host: start a program there, and change its link and its settings.
func (c *Client) hostItems(name string) []menuItem {
	items := []menuItem{
		item("New window on "+name, "new-window-on:"+name),
		item("Split right on "+name, "split-right-on:"+name),
		item("Split down on "+name, "split-down-on:"+name),
		item("Float a new pane on "+name, "float-on:"+name),
	}
	if c.hosts != nil {
		items = append(items,
			item("New session on "+name, "new-session-on:"+name),
			item("Show everything on "+name, "host-open:"+name),
			item("Sessions on "+name+"…", "host-sessions:"+name),
			item("Connect again", "host-connect:"+name),
			item("Disconnect", "host-disconnect:"+name),
			item("Settings of "+name+"…", "host-form:"+name),
		)
		if _, named := c.hosts.Entry(name); named {
			items = append(items, item("Forget "+name, "host-forget:"+name))
		}
	}
	return items
}

// remoteSessions lists a host's sessions in a menu. Picking one shows it.
func (c *Client) remoteSessions(p *tml.Program, msg remoteSessionsMsg) {
	if !c.report(p, msg.err) {
		return
	}
	if len(msg.names) == 0 {
		c.say(p, msg.host+" has no session of its own")
		return
	}
	items := make([]menuItem, 0, len(msg.names))
	for _, name := range msg.names {
		items = append(items, item(name, "mirror:"+msg.host+"\t"+name))
	}
	c.openMenu("Sessions on "+msg.host, spot{}, items)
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
	if !c.report(p, msg.err) || len(msg.made) > 0 {
		return
	}
	if s := c.sessionOn(msg.host); s != nil {
		c.show(s)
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

// onHost is the line under a verb that makes its pane on a host the user picks. Its submenu lists this machine,
// the hosts the server knows, and any other. A server with no hosts has no such line.
func (c *Client) onHost(verb string) []menuItem {
	if c.hosts == nil {
		return nil
	}
	hosts := []menuItem{item("This machine", verb+"-on:"+mux.LocalHost)}
	for _, name := range c.hosts.Names() {
		hosts = append(hosts, item(name, verb+"-on:"+name))
	}
	hosts = append(hosts, item("Other…", "host-prompt:"+verb))
	// The line says all of what it does, as "Split right on host" does, with no need to open it.
	return []menuItem{submenu(spawnVerbs[verb]+" host", hosts)}
}

// spawnOn makes a pane on a host: a new window or a split of the pane in focus.
func (c *Client) spawnOn(p *tml.Program, verb, host string) {
	spawn := mux.Spawn{Host: host}
	switch verb {
	case "new-window":
		c.report(p, c.mux.NewWindow(c.session, spawn))
	case "new-tab":
		c.report(p, c.mux.NewTab(c.session, nil, spawn))
	case "split-right":
		c.report(p, c.mux.Split(c.session, layout.Columns, spawn))
	case "split-down":
		c.report(p, c.mux.Split(c.session, layout.Rows, spawn))
	case "float":
		c.report(p, c.mux.FloatPane(c.session, spawn))
	case "new-session":
		c.newSessionOn(p, host)
	}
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
	case "host-prompt":
		verb := arg
		c.openPrompt(strings.ToLower(spawnVerbs[verb])+": a host or an ssh destination", "", func(p *tml.Program, value string) {
			if value != "" {
				c.spawnOn(p, verb, value)
			}
		})
	case "new-window-on", "new-tab-on", "split-right-on", "split-down-on", "float-on", "new-session-on":
		c.spawnOn(p, name[:len(name)-len("-on")], arg)
	case "host-sessions":
		if c.hosts != nil {
			host := arg
			c.say(p, "asking "+host+" for its sessions")
			go func() {
				names, err := c.hosts.Sessions(host)
				p.Send(remoteSessionsMsg{host: host, names: names, err: err})
			}()
		}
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
	case "host-connect":
		if c.hosts != nil {
			c.report(p, c.hosts.Connect(arg))
		}
	case "host-disconnect":
		if c.hosts != nil {
			c.report(p, c.hosts.Disconnect(arg))
		}
	default:
		return false
	}
	return true
}
