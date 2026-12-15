// list.go holds the listing of every pane, and how a target names one pane.

package mux

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/layout"
)

// PaneLine is one pane in a listing.
type PaneLine struct {
	PaneInfo
	Session    string
	Window     int
	WindowName string
	// Active is set on the pane a command acts on when its target names only the session.
	Active   bool
	Floating bool
	// Pid is the process the pane started. It is zero for a program on another host.
	Pid int
	// Bells counts the bells of the program. Bell and Activity are the marks nobody looked at yet.
	Bells          int
	Bell, Activity bool
}

// PaneList lists every pane, a session at a time and a window at a time. A pane that several windows show has a line
// for each.
func (m *Mux) PaneList() []PaneLine {
	type found struct {
		line PaneLine
		pane *Pane
	}
	m.mu.Lock()
	var all []found
	for _, s := range m.sessions {
		for i, w := range s.windows {
			ids := make([]layout.ID, 0, len(w.panes))
			for id := range w.panes {
				ids = append(ids, id)
			}
			slices.SortFunc(ids, func(a, b layout.ID) int { return w.panes[a].ID - w.panes[b].ID })
			for _, id := range ids {
				floating := slices.ContainsFunc(w.floats, func(f floating) bool { return f.id == id })
				all = append(all, found{pane: w.panes[id], line: PaneLine{
					Session: s.Name, Window: i, WindowName: w.Name, Active: i == s.active && id == w.active,
					Floating: floating,
				}})
			}
		}
	}
	m.mu.Unlock()

	lines := make([]PaneLine, 0, len(all))
	for _, f := range all {
		p, line := f.pane, f.line
		p.Refresh()
		line.PaneInfo = p.Info()
		line.Bells, line.Bell, line.Activity = int(p.bells.Load()), p.belled.Load(), p.activity.Load()
		if local, ok := p.backend.(interface{ Pid() int }); ok {
			line.Pid = local.Pid()
		}
		lines = append(lines, line)
	}
	return lines
}

// LocalDirs lists the working directory of each program that runs on this machine, as the last Refresh read it,
// each directory one time.
func (m *Mux) LocalDirs() []string {
	m.mu.Lock()
	var panes []*Pane
	for _, s := range m.sessions {
		for _, w := range s.windows {
			for _, p := range w.panes {
				panes = append(panes, p)
			}
		}
	}
	m.mu.Unlock()
	seen := set.New[string]()
	var dirs []string
	for _, p := range panes {
		info := p.Info()
		if info.Host != "" || info.Dir == "" || seen.Contains(info.Dir) {
			continue
		}
		seen.Add(info.Dir)
		dirs = append(dirs, info.Dir)
	}
	return dirs
}

// FindPane is the pane a target names, and the session of the window it was found in. A target is a session, for
// its active pane. SESSION:N is the active pane of window N of a session. %N is the pane with id N.
func (m *Mux) FindPane(target string) (*Pane, *Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rest, ok := strings.CutPrefix(target, "%"); ok {
		if id, err := strconv.Atoi(rest); err == nil {
			return m.paneByID(id)
		}
	}
	s, err := m.resolve(target)
	if err == nil {
		return activeOf(s, s.window())
	}
	// A session can have a colon in its name, so the whole target is tried as a name first.
	at := strings.LastIndex(target, ":")
	if at < 0 {
		return nil, nil, err
	}
	index, numErr := strconv.Atoi(target[at+1:])
	if numErr != nil {
		return nil, nil, err
	}
	s, err = m.resolve(target[:at])
	if err != nil {
		return nil, nil, err
	}
	if index < 0 || index >= len(s.windows) {
		return nil, nil, fmt.Errorf("session %q has no window %d", s.Name, index)
	}
	return activeOf(s, s.windows[index])
}

// activeOf is the pane in focus of a window.
func activeOf(s *Session, w *Window) (*Pane, *Session, error) {
	if w == nil || w.panes[w.active] == nil {
		return nil, nil, fmt.Errorf("session %q has no pane", s.Name)
	}
	return w.panes[w.active], s, nil
}

// paneByID is the pane with an id. The caller holds the lock.
func (m *Mux) paneByID(id int) (*Pane, *Session, error) {
	for _, s := range m.sessions {
		for _, w := range s.windows {
			for _, p := range w.panes {
				if p.ID == id {
					return p, s, nil
				}
			}
		}
	}
	return nil, nil, fmt.Errorf("no pane %%%d", id)
}

// CaptureHistory is the text of the pane's screen, with lines of its history before it. A negative count is all
// of the history.
func (p *Pane) CaptureHistory(lines int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	history := p.screen.HistoryLen()
	if lines < 0 || lines > history {
		lines = history
	}
	var out strings.Builder
	for i := history - lines; i < history; i++ {
		var row strings.Builder
		for _, cell := range p.screen.HistoryRow(i) {
			row.WriteString(p.screen.Text(cell))
		}
		out.WriteString(strings.TrimRight(row.String(), " "))
		out.WriteByte('\n')
	}
	out.WriteString(p.screen.String())
	return out.String()
}
