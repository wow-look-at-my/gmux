// state.go holds what a host tells its panes: the state of its link, and what tmux writes outside its answers.

package hosts

import (
	"strconv"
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
	h.mu.Unlock()
	h.poke()
}

// drew asks the panes of the host for a frame: the console drew something.
func (h *host) drew() {
	h.mu.Lock()
	remotes := append([]*remote(nil), h.remotes...)
	h.mu.Unlock()
	for _, r := range remotes {
		r.sink.Wake()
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
		sinks := make([]mux.Sink, 0, len(h.remotes))
		for _, r := range h.remotes {
			sinks = append(sinks, r.sink)
		}
		h.mu.Unlock()
		for _, sink := range sinks {
			sink.Link(info)
		}
	}
}

// info is what a pane shows of the link. The caller holds the host's lock.
func (h *host) info() mux.LinkInfo {
	s := h.state
	info := mux.LinkInfo{Host: h.cfg.Name, Since: s.Since, Message: s.Message, Console: h.link.Console()}
	prompting := s.Prompt && !h.promptAt.IsZero() && time.Since(h.promptAt) >= promptGrace
	info.Prompt = prompting
	switch {
	case s.Phase == link.Up && h.ready:
		info.State = mux.LinkUp
	case s.Phase == link.Waiting || s.Phase == link.Idle || prompting:
		info.State = mux.LinkWaiting
	case s.EverUp:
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
	if n.h.mirror != nil && n.h.mirrorNote(name) {
		return
	}
	switch name {
	case "pause":
		// tmux stopped sending a pane's output to a reader that fell behind. A resync reads it again and goes on.
		if number, ok := tmuxctl.PaneID(strings.TrimSpace(rest)); ok {
			if r := n.h.byNumber(number); r != nil {
<<<<<<< HEAD
				n.h.logf("%s: tmux paused the pane %s, which this server fell behind on: reading it again", n.h.cfg.Name, strings.TrimSpace(rest))
=======
>>>>>>> origin/master
				r.resync()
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
	version = strings.TrimPrefix(version, "next-")
	if version == "master" {
		return true
	}
	major, rest, _ := strings.Cut(version, ".")
	minor := rest
	for i, r := range rest {
		if r < '0' || r > '9' {
			minor = rest[:i]
			break
		}
	}
	ma, err := strconv.Atoi(major)
	if err != nil {
		return false
	}
	mi, _ := strconv.Atoi(minor)
	return ma > 3 || (ma == 3 && mi >= 2)
}
