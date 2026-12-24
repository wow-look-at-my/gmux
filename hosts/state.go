// state.go holds what a host tells its panes: the state of its link, and what tmux writes outside its answers.

package hosts

import (
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// changed takes a new state of the link. The link calls it with no lock held.
func (h *host) changed(s link.State) {
	h.mu.Lock()
	if s.Prompt && !h.state.Prompt {
		h.promptAt = time.Now()
		time.AfterFunc(promptGrace, h.poke)
	}
	if !s.Prompt {
		h.promptAt = time.Time{}
	}
	h.state = s
	passed := h.passBy(s)
	// A keeper that is there only for its mirrors found no gmux server to carry them.
	none := h.mirror == nil && h.carrying && s.Phase == link.Retrying && h.ran(s)
	h.mu.Unlock()
	if passed != "" {
		h.logf("%s: its %s started and did not come up (%s): the next try goes on without it", h.cfg.Name, passed, s.Message)
	}
	h.poke()
	if h.mirror != nil {
		if s.Phase == link.Retrying {
			h.vanished(s.Message)
		}
		return
	}
	if none {
		h.cannotCarry(s.Message)
		return
	}
	h.carry()
}

// passBy makes the next try of a host that picks for itself pass by the
// keeper that failed: its gmux, then its tmux. It does so only for a keeper
// that the host ran and that ended before it answered as one gmux can use. A
// host that holds a program some keeper started keeps to that keeper, where
// the program is. The caller holds the host's lock. It returns the keeper it passes by.
func (h *host) passBy(s link.State) string {
	if s.Phase != link.Retrying || !h.missed {
		return ""
	}
	h.missed = false
	if !h.ran(s) || h.skip >= len(keeperKinds) || len(h.kills) > 0 || len(h.orphans) > 0 {
		return ""
	}
	for _, r := range h.remotes {
		r.mu.Lock()
		started := r.started
		r.mu.Unlock()
		if started {
			return ""
		}
	}
	// One failure can be chance. A keeper is passed by when it missed again with no answer between.
	if h.misses++; h.misses < missLimit {
		return ""
	}
	h.misses = 0
	failed := keeperKinds[h.skip]
	h.skip++
	return failed
}

// missLimit is how many times in a row a keeper misses before its host passes it by.
const missLimit = 2

// keeperKinds are the keepers a host that picks for itself tries before script, in order.
var keeperKinds = []string{"gmux", "tmux"}

// drew asks the panes of the host for a frame: the console drew something.
func (h *host) drew() {
	h.mu.Lock()
	remotes := append([]*remote(nil), h.remotes...)
	riders := append([]*host(nil), h.riders...)
	h.mu.Unlock()
	for _, r := range remotes {
		r.sink.Wake()
	}
	// A mirror with no channel shows this console too.
	for _, r := range riders {
		r.drew()
	}
}

// poke asks tell to give the panes the link's state.
func (h *host) poke() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// tell gives each pane of the host the link's state, in order, from one goroutine.
func (h *host) tell() {
	for {
		select {
		case <-h.wake:
		case <-h.stop:
			return
		}
		h.mu.Lock()
		info := h.info()
		remotes := append([]*remote(nil), h.remotes...)
		h.mu.Unlock()
		for _, r := range remotes {
			// A program with a connection of its own shows that one.
			if c := r.carried(); c != nil {
				r.sink.Link(c.info(info))
				continue
			}
			r.sink.Link(info)
		}
	}
}

// info is what a pane shows of the link. The caller holds the host's lock.
func (h *host) info() mux.LinkInfo {
	s := h.state
	info := mux.LinkInfo{Host: h.cfg.Name, Since: s.Since, Message: s.Message, Console: h.link.Console()}
	if h.carrier != nil {
		// A mirror that rides its keeper's connection has no transport of its own to ask a question.
		info.Console = h.carrier.link.Console()
	}
	prompting := s.Prompt && !h.promptAt.IsZero() && time.Since(h.promptAt) >= promptGrace
	info.Prompt = prompting
	switch {
	case s.Phase == link.Up && h.ready:
		info.State = mux.LinkUp
	case s.Phase == link.Idle || prompting:
		info.State = mux.LinkWaiting
	case s.EverUp || s.Failure != link.None:
		info.State = mux.LinkStale
	default:
		info.State = mux.LinkStarting
	}
	return info
}

// notes takes what tmux writes outside its answers.
type notes struct{ h *host }

func (n notes) Output(pane int, data []byte) {
	if r := n.h.byNumber(pane); r != nil {
		r.output(data)
	}
}

func (n notes) Notify(name, rest string) {
	if name == tmuxctl.ChannelNote {
		n.h.channelData(rest)
		return
	}
	if n.h.mirror != nil && n.h.mirrorNote(name, rest) {
		return
	}
	switch name {
	case "session-changed":
		// tmux moved the keeper to another session: its own ended. The next connection finds or makes one.
		if id, _, _ := strings.Cut(rest, " "); n.h.movedFrom(id) {
			if c := n.h.current(); c != nil {
				n.h.fail(c, errDrop)
			}
		}
	case "pause":
		// tmux stopped sending a pane's output to a reader that fell behind. A resync reads it again and goes on.
		if number, ok := tmuxctl.PaneID(strings.TrimSpace(rest)); ok {
			if r := n.h.byNumber(number); r != nil {
				n.h.logf("%s: tmux paused the pane %s, which this server fell behind on: reading it again", n.h.cfg.Name, strings.TrimSpace(rest))
				r.paused()
			}
		}
	case "window-close", "unlinked-window-close":
		if fields := strings.Fields(rest); len(fields) > 0 {
			if r := n.h.byWindow(fields[0]); r != nil {
				r.finish(0, "")
			}
		}
	}
}

// supported reports whether a tmux version has the control mode gmux speaks.
func supported(version string) bool {
	if strings.TrimPrefix(version, "next-") == "master" {
		return true
	}
	major, _, ok := tmuxctl.Version(version)
	return ok && major >= 3
}
