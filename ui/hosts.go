// hosts.go holds what a client shows and does about the hosts that run its programs: the host cell of the
// information row. The menu of a host, and the list a new pane's host is picked from.

package ui

import (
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
	// Describe is one line about a host, for its tooltip.
	Describe(name string) string
	Connect(name string) error
	Disconnect(name string) error
	// Sessions lists the tmux sessions on a host. It waits for the host.
	Sessions(name string) ([]string, error)
	// Mirror shows a tmux session of a host in a new session of a multiplexer. It does not wait.
	Mirror(mx *mux.Mux, name, target string) (*mux.Session, error)
	// Entry is a host as the user named it. ok is false for a name nobody registered.
	Entry(name string) (h hosts.Host, ok bool)
	// Put names a host, or replaces the host of that name.
	Put(h hosts.Host) error
	// Forget takes a host out of the hosts the user named. Its programs keep running there.
	Forget(name string) error
}

// remoteSessionsMsg is a host's list of its tmux sessions, which came back while the program ran on.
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
		label, look = label+" waits for you", "chip.linkAsk"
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
func (c *Client) hostMenu(name string, x, y int) {
	if name == "" {
		return
	}
	items := []menuItem{
		{"New window on " + name, "new-window-on:" + name},
		{"Split right on " + name, "split-right-on:" + name},
		{"Split down on " + name, "split-down-on:" + name},
		{"Float a new pane on " + name, "float-on:" + name},
	}
	if c.hosts != nil {
		items = append(items,
			menuItem{"New session on " + name, "new-session-on:" + name},
			menuItem{"tmux sessions on " + name + "…", "host-sessions:" + name},
			menuItem{"Connect again", "host-connect:" + name},
			menuItem{"Disconnect", "host-disconnect:" + name},
			menuItem{"Settings of " + name + "…", "host-form:" + name},
		)
		if _, named := c.hosts.Entry(name); named {
			items = append(items, menuItem{"Forget " + name, "host-forget:" + name})
		}
	}
	c.openMenu("@"+name, x, y, items)
}

// remoteSessions lists a host's tmux sessions in a menu. Picking one shows it.
func (c *Client) remoteSessions(p *tml.Program, msg remoteSessionsMsg) {
	if !c.report(p, msg.err) {
		return
	}
	if len(msg.names) == 0 {
		c.say(p, msg.host+" has no tmux session of its own")
		return
	}
	items := make([]menuItem, 0, len(msg.names))
	for _, name := range msg.names {
		items = append(items, menuItem{name, "mirror:" + msg.host + "\t" + name})
	}
	c.openMenu("tmux on "+msg.host, c.width/3, c.height/3, items)
}

// hostItems are the items of a menu that make a pane on a host the user picks. A server with no hosts offers none.
func (c *Client) hostItems(verbs ...string) []menuItem {
	if c.hosts == nil {
		return nil
	}
	items := make([]menuItem, 0, len(verbs))
	for _, verb := range verbs {
		items = append(items, menuItem{spawnVerbs[verb] + "…", "choose-host:" + verb})
	}
	return items
}

// spawnMenu lists the host picks of a new pane, under the line the main menu
// keeps for them.
func (c *Client) spawnMenu(x, y int) {
	c.openMenu("on a host", x, y, c.hostItems("new-window", "split-right", "split-down", "float", "new-session"))
}

// hostChooser lists the hosts a new pane can run on: this machine, the hosts the server knows, and any other.
func (c *Client) hostChooser(verb string, x, y int) {
	if _, ok := spawnVerbs[verb]; !ok || c.hosts == nil {
		return
	}
	items := []menuItem{{"This machine", verb + "-on:" + mux.LocalHost}}
	for _, name := range c.hosts.Names() {
		items = append(items, menuItem{name, verb + "-on:" + name})
	}
	items = append(items, menuItem{"Other…", "host-prompt:" + verb})
	c.openMenu(strings.ToLower(spawnVerbs[verb]), x, y, items)
}

// spawnOn makes a pane on a host: a new window or a split of the pane in focus.
func (c *Client) spawnOn(p *tml.Program, verb, host string) {
	spawn := mux.Spawn{Host: host}
	switch verb {
	case "new-window":
		c.report(p, c.mux.NewWindow(c.session, spawn))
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
func (c *Client) actHost(p *tml.Program, name, arg string, x, y int) bool {
	switch name {
	case "host-menu":
		// The host cell names no host: it is the host of the pane in focus.
		if arg != "" {
			c.hostMenu(arg, x, y)
		} else if pane := c.mux.ActivePane(c.session); pane != nil {
			c.hostMenu(pane.Info().Host, x, y)
		}
	case "hosts":
		c.hostsMenu(x, y)
	case "spawn-menu":
		c.spawnMenu(x, y)
	case "host-form":
		c.openHostForm(arg)
	case "host-forget":
		if c.hosts != nil && c.report(p, c.hosts.Forget(arg)) {
			c.say(p, "forgot the host "+arg+", and its programs run on")
		}
	case "choose-host":
		c.hostChooser(arg, x, y)
	case "host-prompt":
		verb := arg
		c.openPrompt(strings.ToLower(spawnVerbs[verb])+": a host or an ssh destination", "", func(p *tml.Program, value string) {
			if value != "" {
				c.spawnOn(p, verb, value)
			}
		})
	case "new-window-on", "split-right-on", "split-down-on", "float-on", "new-session-on":
		c.spawnOn(p, name[:len(name)-len("-on")], arg)
	case "host-sessions":
		if c.hosts != nil {
			host := arg
			c.say(p, "asking "+host+" for its tmux sessions")
			go func() {
				names, err := c.hosts.Sessions(host)
				p.Send(remoteSessionsMsg{host: host, names: names, err: err})
			}()
		}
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
