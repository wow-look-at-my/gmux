// control_mirror.go holds a control client that mirrors a session of this server. A gmux on another host shows
// the session as it is here, and its user's changes come back as commands.

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// own finds a session of that exact name for a gmux on another host to show. A mirror is refused: servers that show
// the mirrors of each other show each session again and again. The other gmux shows the words of the error, and
// closes its view when they say "has no session named".
func (s *Server) own(target string) (*mux.Session, error) {
	found, err := s.mux.Find(target)
	if err != nil || found.Name != target {
		return nil, fmt.Errorf("the gmux server on this host has no session named %q: the session ended, or the server that held it did", target)
	}
	if info, ok := s.mux.Info(found); ok && info.Host != "" {
		return nil, fmt.Errorf("the gmux server on this host has no session named %q of its own: it shows a session of %s", target, info.Host)
	}
	return found, nil
}

// mirrorWatch tells the far side when the session's structure changes, and ends the client with the session. The
// watcher only signals: reading the structure calls into the multiplexer, which a watcher must not do.
func (c *control) mirrorWatch() (stop func()) {
	changed := make(chan struct{}, 1)
	done := make(chan struct{})
	unwatch := c.s.mux.Watch(func(event mux.Event) {
		if event.Session != c.mirror {
			return
		}
		if event.Kind == mux.Ended {
			go c.close()
			return
		}
		if event.Kind == mux.Changed {
			select {
			case changed <- struct{}{}:
			default:
			}
		}
	})
	named, _ := c.s.mux.Info(c.mirror)
	go func() {
		var last mux.Structure
		for {
			select {
			case <-done:
				return
			case <-changed:
			}
			st, ok := c.s.mux.Structure(c.mirror)
			if !ok {
				c.close()
				return
			}
			// The far side attaches by the name of the session, so it hears of a new one as tmux says it.
			if info, ok := c.s.mux.Info(c.mirror); ok && info.Name != named.Name {
				named = info
				c.note("%session-renamed $" + strconv.Itoa(c.mirror.ID) + " " + info.Name)
			}
			c.tapMirror()
			if !reflect.DeepEqual(st, last) {
				last = st
				c.note("%layout-change")
			}
		}
	}()
	return func() {
		unwatch()
		close(done)
	}
}

// tapMirror sends the output of every pane of the mirrored session from now on.
func (c *control) tapMirror() {
	for _, p := range c.s.mux.Panes(c.mirror) {
		c.tap(p, false)
	}
}

// answerMirror runs a command of a mirror's client.
func (c *control) answerMirror(cmd tmuxctl.Cmd) ([]string, error) {
	flags, args := parseFlags(cmd[1:], "dlpHPsuwZvhab")
	s := c.mirror
	switch cmd[0] {
	case "display-message":
		if len(args) == 0 {
			return nil, nil
		}
		vars := c.s.standing(map[string]string{"version": ControlVersion, "session_id": "$" + strconv.Itoa(s.ID)})
		return []string{expand(args[0], vars)}, nil
	case "refresh-client":
		if size := flags["C"]; size != "" {
			var cols, rows int
			if _, err := fmt.Sscanf(strings.ReplaceAll(size, ",", "x"), "%dx%d", &cols, &rows); err == nil {
				c.s.mux.Attach(s, c.id, cols, rows)
			}
		}
		return nil, nil
	case "list-windows":
		st, _ := c.s.mux.Structure(s)
		var lines []string
		for i, w := range st.Windows {
			floats := make([]tmuxctl.Float, len(w.Floats))
			for j, f := range w.Floats {
				floats[j] = tmuxctl.Float{Pane: f.Pane, Rect: f.Rect}
			}
			lines = append(lines, expand(flags["F"], map[string]string{
				"window_id": w.Key, "window_active": flag(i == st.Active), "window_zoomed_flag": flag(w.Zoomed),
				"window_layout": tmuxctl.FormatLayout(w.Layout), "window_name": w.Name,
				tmuxctl.FloatsVar: tmuxctl.FormatFloats(floats), tmuxctl.GutterVar: strconv.Itoa(st.Gutter),
				tmuxctl.TabsVar: tmuxctl.FormatTabs(tabsOf(w)), tmuxctl.TabRowsVar: strconv.Itoa(st.TabRows),
				tmuxctl.TreeVar: treeOf(w),
			}))
		}
		return lines, nil
	case "list-panes":
		st, _ := c.s.mux.Structure(s)
		panes := map[int]*mux.Pane{}
		for _, p := range c.s.mux.Panes(s) {
			panes[p.ID] = p
		}
		var lines []string
		for _, w := range st.Windows {
			ids := leaves(w.Layout)
			for _, f := range w.Floats {
				ids = append(ids, f.Pane)
			}
			for _, place := range tabsOf(w) {
				for _, n := range place.Panes {
					if n != place.Shown {
						ids = append(ids, n)
					}
				}
			}
			// The whole layout names the panes behind a tab that holds several, which no place of tabs lists.
			listed := set.New[int]()
			for _, n := range ids {
				listed.Add(n)
			}
			for _, n := range treeLeaves(w.Tree) {
				if listed.Contains(n) {
					continue
				}
				listed.Add(n)
				ids = append(ids, n)
			}
			for _, id := range ids {
				// The far side names a pane's tab after its program, as for a pane it keeps.
				var info mux.PaneInfo
				if p := panes[id]; p != nil {
					info = p.Info()
				}
				lines = append(lines, expand(flags["F"], map[string]string{
					"pane_id": "%" + strconv.Itoa(id), "pane_active": flag(id == w.Active), "window_id": w.Key,
					"pane_current_command": info.Command, "pane_current_path": info.Dir,
					"pane_dead": "0", "pane_dead_status": "0",
				}))
			}
		}
		c.tapMirror()
		return lines, nil
	case "new-tab":
		tab, err := c.mirrorTab(flags["t"])
		if err != nil {
			return nil, err
		}
		return nil, c.s.mux.NewTabBeside(s, tab, mux.Spawn{})
	case "move-tab":
		if len(args) != 3 {
			return nil, errors.New("move-tab needs a pane, a place and an index")
		}
		// A tab moves in the window on screen, so the window of its target comes on screen first.
		target, err := c.mirrorTab(flags["t"])
		if err != nil {
			return nil, err
		}
		tab, err := c.mirrorTab(args[0])
		if err != nil {
			return nil, err
		}
		place := slices.Index(tmuxctl.TabPlaces, args[1])
		index, err := strconv.Atoi(args[2])
		if place < 0 || err != nil {
			return nil, fmt.Errorf("move-tab: no such place: %s %s", args[1], args[2])
		}
		return nil, c.s.mux.MoveGroup(s, tab, target, mux.Place(place), index)
	case "new-float":
		index, err := c.mirrorWindow(flags["t"])
		if err != nil {
			return nil, err
		}
		c.s.mux.SelectWindow(s, index)
		return nil, c.s.mux.FloatPane(s, mux.Spawn{})
	case "toggle-float":
		p, err := c.mirrorPane(flags["t"])
		if err != nil {
			return nil, err
		}
		c.s.mux.FocusPane(s, p)
		return nil, c.s.mux.ToggleFloat(s)
	case "move-float":
		p, err := c.mirrorPane(flags["t"])
		if err != nil {
			return nil, err
		}
		if len(args) == 0 {
			return nil, errors.New("move-float needs a place")
		}
		rect, err := tmuxctl.ParseRect(args[0])
		if err != nil {
			return nil, err
		}
		// A floating pane moves in the window on screen, so its window comes on screen.
		c.s.mux.FocusPane(s, p)
		c.s.mux.MoveFloat(s, p, rect)
		return nil, nil
	case "send-keys":
		// The keys are the input of the user of the gmux on the other host.
		c.s.mux.Input(s, c.id)
		return nil, c.sendKeysTo(c.mirrorPane(flags["t"]))(flags, args)
	case "split-window":
		p, err := c.mirrorPane(flags["t"])
		if err != nil {
			return nil, err
		}
		dir := layout.Rows
		if flags["h"] != "" {
			dir = layout.Columns
		}
		c.s.mux.FocusPane(s, p)
		return nil, c.s.mux.Split(s, dir, mux.Spawn{})
	case "new-window":
		return nil, c.s.mux.NewWindow(s, mux.Spawn{})
	case "select-window":
		index, err := c.mirrorWindow(flags["t"])
		if err != nil {
			return nil, err
		}
		c.s.mux.SelectWindow(s, index)
		return nil, nil
	case "select-pane":
		p, err := c.mirrorPane(flags["t"])
		if err != nil {
			return nil, err
		}
		c.s.mux.FocusPane(s, p)
		return nil, nil
	case "resize-pane":
		p, err := c.mirrorPane(flags["t"])
		if err != nil {
			return nil, err
		}
		if flags["Z"] != "" {
			c.s.mux.FocusPane(s, p)
			c.s.mux.ToggleZoom(s)
		}
		return nil, nil
	case "swap-pane":
		a, err := c.mirrorPane(flags["s"])
		if err != nil {
			return nil, err
		}
		b, err := c.mirrorPane(flags["t"])
		if err != nil {
			return nil, err
		}
		return nil, c.s.mux.SwapPanes(s, a, b)
	case "select-layout":
		index, err := c.mirrorWindow(flags["t"])
		if err != nil {
			return nil, err
		}
		if len(args) == 0 {
			return nil, errors.New("select-layout needs a layout")
		}
		cells, err := tmuxctl.ParseLayout(args[0])
		if err != nil {
			return nil, err
		}
		return nil, c.s.mux.SetLayout(s, index, cells)
	case "swap-window":
		from, err := c.mirrorWindow(flags["s"])
		if err != nil {
			return nil, err
		}
		to, err := c.mirrorWindow(flags["t"])
		if err != nil {
			return nil, err
		}
		c.s.mux.MoveWindow(s, from, to)
		return nil, nil
	case "rename-window":
		index, err := c.mirrorWindow(flags["t"])
		if err != nil {
			return nil, err
		}
		if len(args) > 0 {
			c.s.mux.RenameWindow(s, index, args[0])
		}
		return nil, nil
	case "kill-pane":
		p, err := c.mirrorPane(flags["t"])
		if err != nil {
			return nil, err
		}
		c.s.mux.ClosePane(p)
		return nil, nil
	}
	return nil, fmt.Errorf("unknown command: %s", cmd[0])
}

// mirrorPane is the pane of the mirrored session a pane target names.
func (c *control) mirrorPane(target string) (*mux.Pane, error) {
	id, ok := tmuxctl.PaneID(target)
	if !ok {
		return nil, fmt.Errorf("can't find pane: %s", target)
	}
	if p := c.s.mux.PaneByID(c.mirror, id); p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("can't find pane: %s", target)
}

// mirrorTab is the tab of the mirrored session a target names: a pane, or a group by its key. The window that
// holds it comes on screen, where a tab is made and moved.
func (c *control) mirrorTab(target string) (layout.ID, error) {
	id := layout.ID(0)
	if n, ok := tmuxctl.GroupID(target); ok {
		id = layout.ID(-n)
	} else if p, err := c.mirrorPane(target); err != nil {
		return 0, err
	} else {
		id = layout.ID(p.ID)
	}
	if !c.s.mux.RaiseTab(c.mirror, id) {
		return 0, fmt.Errorf("can't find tab: %s", target)
	}
	return id, nil
}

// treeOf is the whole layout of a window as control mode writes it: nothing for a window that says none.
func treeOf(w mux.MirrorWindow) string {
	if w.Tree == nil {
		return ""
	}
	out, err := json.Marshal(w.Tree)
	if err != nil {
		return ""
	}
	return string(out)
}

// treeLeaves lists the ids of the panes of a whole layout, those behind a tab too.
func treeLeaves(n *layout.Node) []int {
	switch {
	case n == nil:
		return nil
	case len(n.Tabs) > 0:
		var out []int
		for i := range n.Tabs {
			out = append(out, treeLeaves(&n.Tabs[i])...)
		}
		return out
	case n.A == nil || n.B == nil:
		return []int{int(n.ID)}
	}
	return append(treeLeaves(n.A), treeLeaves(n.B)...)
}

// mirrorWindow is the index of the window of the mirrored session a window target names.
func (c *control) mirrorWindow(target string) (int, error) {
	id, ok := tmuxctl.WindowID(target)
	if !ok {
		return -1, fmt.Errorf("can't find window: %s", target)
	}
	if index := c.s.mux.WindowIndex(c.mirror, id); index >= 0 {
		return index, nil
	}
	return -1, fmt.Errorf("can't find window: %s", target)
}

// tabsOf is the places of a window that hold several panes, as control mode writes them.
func tabsOf(w mux.MirrorWindow) []tmuxctl.Tabs {
	places := make([]tmuxctl.Tabs, 0, len(w.Stacks))
	for _, st := range w.Stacks {
		place := tmuxctl.Tabs{Shown: int(st.Shown)}
		for _, id := range st.Tabs {
			place.Panes = append(place.Panes, int(id))
		}
		places = append(places, place)
	}
	return places
}

func flag(on bool) string {
	if on {
		return "1"
	}
	return "0"
}

// leaves lists the ids of a layout's panes, in order.
func leaves(c layout.Cell) []int {
	if len(c.Kids) == 0 {
		return []int{int(c.ID)}
	}
	var out []int
	for _, kid := range c.Kids {
		out = append(out, leaves(kid)...)
	}
	return out
}
