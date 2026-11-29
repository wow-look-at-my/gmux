// hostform.go holds the form a host is named and changed in, and the list of every host.

package ui

import (
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/sema"
)

// formID is the id of the form.
const formID = "form"

// formFields are the lines of text of the form, in order. A field's element is form-NAME.
var formFields = []string{"name", "dest", "via", "tmux", "session", "ssh"}

type formField struct {
	value  string
	cursor int
}

// hostForm is a host being named or changed.
type hostForm struct {
	// editing is the name the host had when the form opened. A new host has none.
	editing             string
	fields              map[string]*formField
	local, gmux, master bool
	// failed is why the last save did not go through.
	failed string
}

// openHostForm asks for a host: a new one, or the host of a name with what.
func (c *Client) openHostForm(name string) {
	if c.hosts == nil {
		return
	}
	h := hosts.Host{Name: name}
	if entry, ok := c.hosts.Entry(name); ok {
		h = entry
	}
	f := &hostForm{editing: name, fields: map[string]*formField{}, local: h.Kind == "local", gmux: h.Gmux, master: h.OwnMaster}
	values := map[string]string{
		"name": h.Name, "dest": h.Dest, "via": strings.Join(h.Via, " "), "tmux": strings.Join(h.Tmux, " "),
		"session": h.Session, "ssh": strings.Join(h.SSH, " "),
	}
	for _, key := range formFields {
		f.fields[key] = &formField{value: values[key], cursor: len([]rune(values[key]))}
	}
	c.closeOverlay()
	c.form = f
}

// formProps adds what the form draws from.
func (c *Client) formProps(props tml.Props) {
	f := c.form
	if f == nil {
		return
	}
	title := "a new host"
	if f.editing != "" {
		title = "host " + f.editing
	}
	props["formOpen"] = sema.BoolValue(true)
	props["formTitle"] = sema.StringValue(title)
	props["formError"] = sema.StringValue(f.failed)
	for _, key := range formFields {
		prop := "form" + strings.ToUpper(key[:1]) + key[1:]
		props[prop] = sema.StringValue(f.fields[key].value)
		props[prop+"Cursor"] = sema.StringValue(strconv.Itoa(f.fields[key].cursor))
	}
	props["formLocal"] = sema.BoolValue(f.local)
	props["formGmux"] = sema.BoolValue(f.gmux)
	props["formMaster"] = sema.BoolValue(f.master)
}

// formChanged takes an edit of one of the form's fields.
func (c *Client) formChanged(event tml.Event) {
	if c.form == nil {
		return
	}
	if field := c.form.fields[strings.TrimPrefix(event.ID, formID+"-")]; field != nil {
		field.value, field.cursor = event.Value, event.Cursor
	}
}

// formActivated runs a button, a box or the enter key of the form.
func (c *Client) formActivated(p *tml.Program, event tml.Event) {
	f := c.form
	switch event.Action {
	case "form-save":
		c.saveHost(p)
	case "form-cancel":
		c.closeOverlay()
	case "form-toggle":
		switch event.ID {
		case "form-local":
			f.local = !f.local
		case "form-gmux":
			f.gmux = !f.gmux
		case "form-master":
			f.master = !f.master
		}
	}
}

// saveHost writes the form's host to the user's hosts. A host that cannot be saved stays in the form, with the
// reason under it.
func (c *Client) saveHost(p *tml.Program) {
	f := c.form
	text := func(key string) string { return strings.TrimSpace(f.fields[key].value) }
	h := hosts.Host{
		Name: text("name"), Dest: text("dest"), Session: text("session"), OwnMaster: f.master, Gmux: f.gmux,
		Tmux: words(text("tmux")), SSH: words(text("ssh")),
	}
	via := words(text("via"))
	switch {
	case f.local && len(via) > 0:
		f.failed = "this machine's own tmux takes no command"
		return
	case len(via) > 0:
		h.Kind, h.Via = "command", via
	case f.local:
		h.Kind = "local"
	}
	if err := c.hosts.Put(h); err != nil {
		f.failed = err.Error()
		return
	}
	if _, was := c.hosts.Entry(f.editing); was && f.editing != h.Name {
		// The host took a new name, so the name goes.
		if err := c.hosts.Forget(f.editing); err != nil {
			f.failed = err.Error()
			return
		}
	}
	c.closeOverlay()
	c.say(p, "saved the host "+h.Name)
}

// words splits a command at spaces. An empty command is nil, as a host with no such command has it.
func words(command string) []string {
	if fields := strings.Fields(command); len(fields) > 0 {
		return fields
	}
	return nil
}

// hostsMenu lists every host, each with how it is reached and the state of its link. Picking one opens its menu.
func (c *Client) hostsMenu(x, y int) {
	if c.hosts == nil {
		return
	}
	var items []menuItem
	for _, name := range c.hosts.Names() {
		items = append(items, menuItem{c.hosts.Describe(name), "host-menu:" + name})
	}
	items = append(items, menuItem{"Add a host…", "host-form"})
	c.openMenu("hosts", x, y, items)
}

// stopMenu asks before the server ends, since every session ends with it.
func (c *Client) stopMenu(x, y int) {
	if c.stopServer == nil {
		return
	}
	items := []menuItem{{"Stop gmux, and end every program", "stop-server"}}
	if c.hosts != nil {
		items = append(items, menuItem{"Stop gmux, but keep the programs on other hosts", "stop-server:keep"})
	}
	items = append(items, menuItem{"Keep gmux running", "close-menu"})
	c.openMenu("stop gmux?", x, y, items)
}

// endSessionMenu asks before a session ends, since its programs end with it.
func (c *Client) endSessionMenu(x, y int) {
	info, ok := c.mux.Info(c.session)
	if !ok {
		return
	}
	c.openMenu("end "+info.Name+"?", x, y, []menuItem{
		{"End the session and its programs", "kill-session"},
		{"Keep the session", "close-menu"},
	})
}

// newSessionOn starts a session whose first program runs on a host, and shows it.
func (c *Client) newSessionOn(p *tml.Program, host string) {
	next, err := c.mux.NewSession(mux.SessionOptions{
		Cols: c.width, Rows: max(1, c.height-barRows), Spawn: mux.Spawn{Host: host},
	})
	if c.report(p, err) {
		c.show(next)
	}
}
