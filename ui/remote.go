// remote.go holds the sessions of other hosts in the sessions menu: the cache of them, and the asks that fill it.

package ui

import (
	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/tml"
)

// remoteListMsg is the sessions of a host that is up, for the sessions menu.
type remoteListMsg struct {
	host  string
	names []string
	err   error
}

// remoteItems are the sessions of each host that is up. A session that a mirror here shows is not listed again.
func (c *Client) remoteItems() []menuItem {
	if c.hosts == nil {
		return nil
	}
	shown := set.New[string]()
	for _, info := range c.mux.List() {
		if info.Host != "" {
			shown.Add(info.Host + "\t" + info.Target)
		}
	}
	var items []menuItem
	for _, host := range c.hosts.Up() {
		for _, name := range c.remote[host] {
			if !shown.Contains(host + "\t" + name) {
				items = append(items, item("  "+name+" @"+host, "mirror:"+host+"\t"+name))
			}
		}
	}
	return items
}

// askRemote keeps the menu opened as the one to draw again, and asks each
// host that is up for its sessions. The answers come back as messages, so the
// menu never waits for a host.
func (c *Client) askRemote(p *tml.Program, reopen func()) {
	c.remoteMenu, c.reopen = c.menu, reopen
	if c.hosts == nil {
		return
	}
	for _, host := range c.hosts.Up() {
		go func() {
			names, err := c.hosts.Sessions(host)
			p.Send(remoteListMsg{host: host, names: names, err: err})
		}()
	}
}

// remoteListed keeps a host's sessions, and draws the open sessions menu again with them. A host that failed to
// answer has no lines.
func (c *Client) remoteListed(p *tml.Program, msg remoteListMsg) {
	if c.remote == nil {
		c.remote = map[string][]string{}
	}
	if msg.err != nil {
		delete(c.remote, msg.host)
	} else {
		c.remote[msg.host] = msg.names
	}
	if c.menu == nil || c.menu != c.remoteMenu || c.reopen == nil {
		p.Unchanged()
		return
	}
	old := c.menu
	c.reopen()
	c.remoteMenu = c.menu
	keepMark(old, c.menu)
}

// keepMark puts the mark of each open level of a fresh menu on the line that
// had it in the menu. It opens the same submenus.
func keepMark(old, fresh *tml.Cascade) {
	for depth := 0; depth < old.Depth() && depth < fresh.Depth(); depth++ {
		target := sameLine(old.Items(depth), old.Selected(depth), fresh.Items(depth))
		if target < 0 {
			return
		}
		// The keys are the menu's own way to move the mark, and the mark goes round the ends.
		for range len(fresh.Items(depth)) + 1 {
			if fresh.Selected(depth) == target {
				break
			}
			fresh.Key("down")
		}
		if depth+1 >= old.Depth() || len(fresh.Items(depth)[target].Items) == 0 {
			return
		}
		fresh.Key("right")
	}
}

// sameLine is the line of fresh that is the line marked in old: the one with its action or its label. When it is
// gone the mark stays at the same place. It is negative when old has no mark.
func sameLine(old []menuItem, marked int, fresh []menuItem) int {
	if marked < 0 || marked >= len(old) || len(fresh) == 0 {
		return -1
	}
	want := old[marked]
	for i, line := range fresh {
		if want.Action != "" && line.Action == want.Action {
			return i
		}
	}
	for i, line := range fresh {
		if line.Label == want.Label {
			return i
		}
	}
	return min(marked, len(fresh)-1)
}
