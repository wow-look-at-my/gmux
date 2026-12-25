// describe.go holds the line a listing shows about a host.

package hosts

import (
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/link"
)

// Describe is one line about a host: how it is reached, what keeps its programs, and the state of its link.
func (m *Manager) Describe(name string) string {
	l := m.byName()[name]
	if l == nil {
		// A host with no link is read from the registry. A pane's own host never is: a frame reads this.
		cfg := Host{Name: name}
		if reg, err := m.o.Registry(); err == nil {
			cfg = reg.Find(name)
		}
		return name + " · " + reachedBy(cfg) + " · not connected"
	}
	h := l.keeper
	if h == nil {
		// A host with mirrors only shows a mirror's link, one that is up when there is one.
		h = l.mirrors[0]
		for _, mirror := range l.mirrors {
			mirror.mu.Lock()
			up := mirror.state.Phase == link.Up && mirror.ready
			mirror.mu.Unlock()
			if up {
				h = mirror
				break
			}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	parts := []string{name, reachedBy(h.cfg)}
	if h.version != "" && !h.gmux {
		parts = append(parts, "tmux "+h.version)
	}
	if h.gmux && h.cfg.auto() {
		parts = append(parts, "gmux")
	}
	if h.packed {
		parts = append(parts, "zstd")
	}
	switch h.kind {
	case bareKept:
		parts = append(parts, "no gmux and no tmux: script keeps the programs")
	case bareRaw:
		parts = append(parts, "no gmux, no tmux and no script: a program ends with its connection")
	}
	message := h.state.Message
	if h.state.Phase == link.Up && !h.ready && h.mirror == nil {
		// A link that is up still finds its programs again before they take keys.
		message = "finding its programs"
	}
	if message != "" {
		parts = append(parts, message)
	}
	if l.keeper != nil {
		parts = append(parts, programs(len(h.remotes)))
	}
	if len(l.mirrors) > 0 {
		part := count(len(l.mirrors), "mirror")
		// The mirrors of the sessions of a gmux are channels of the connection to
		// it.
		switch riders := len(h.riders); {
		case l.keeper == nil || riders == 0:
		case riders == len(l.mirrors):
			part += " on one connection"
		default:
			part += ", " + strconv.Itoa(riders) + " on one connection"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " · ")
}

// reachedBy says how a host is reached.
func reachedBy(cfg Host) string {
	switch t := cfg.Transport(); t.Kind {
	case "command":
		return strings.Join(t.Argv, " ")
	case "local":
		switch {
		case cfg.Gmux:
			return "gmux on this machine"
		case cfg.auto():
			return "this machine"
		}
		return "tmux on this machine"
	default:
		way := "ssh " + t.Dest
		if cfg.Share {
			way += " on your own connection"
		}
		if cfg.Forwards {
			way += " with its ports"
		}
		if cfg.Lend {
			way += ", lent to your ssh"
		}
		return way
	}
}

func programs(n int) string { return count(n, "program") }

// count is a number and a noun, plural unless the number is one.
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
