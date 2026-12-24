// mirrorend.go holds how a mirror follows its session on the host: through a rename, and to its end.

package hosts

import (
	"errors"
	"strings"

	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// movedFrom reports whether a session id is another than that of the session
// this connection attached to.
func (h *host) movedFrom(id string) bool {
	mine := h.sessionID()
	return mine != "" && id != "" && id != mine
}

// renamed takes the new name of a session of the host: its id and its name. The mirror of that session follows
// it, so the next connection attaches to the session by the name it has now.
func (h *host) renamed(rest string) {
	id, name, ok := strings.Cut(rest, " ")
	if _, isID := tmuxctl.SessionID(id); !ok || !isID {
		// A tmux that says only the name says it of the session of this client.
		id, name = h.sessionID(), rest
	}
	if id != h.sessionID() || name == "" {
		return
	}
	h.mu.Lock()
	t := h.mirror
	old := t.target
	t.target = name
	h.mu.Unlock()
	if old != name {
		h.logf("%s: its session %s is named %s now", h.cfg.Name, old, name)
		t.mx.RenameMirror(t.session, name)
	}
}

// goneMarks are the texts of a server that runs and no longer has the session a mirror shows.
var goneMarks = []string{"can't find session", "has no session named"}

// serverGone are the texts of a tmux with no server: its sessions went with it.
var serverGone = []string{"no sessions", "no server running", "error connecting to"}

// vanished ends a mirror whose host says that the session is gone. A session that comes back shows again.
func (h *host) vanished(message string) bool {
	h.mu.Lock()
	// A mirror that was in a session of a tmux ends with that tmux server. A gmux comes back with its sessions.
	unsure := h.mirror.unsure || h.version != "" && !h.gmux
	h.mu.Unlock()
	found := false
	for _, mark := range goneMarks {
		found = found || strings.Contains(message, mark)
	}
	for _, mark := range serverGone {
		found = found || unsure && strings.Contains(message, mark)
	}
	if !found {
		return false
	}
	h.mu.Lock()
	t := h.mirror
	done := t.exited
	t.exited = true
	h.mu.Unlock()
	if done {
		return true
	}
	h.logf("%s: its session %s is gone (%s): closing the view of it", h.cfg.Name, t.target, message)
	h.m.forgot(h.cfg.Name, t.target)
	go t.mx.KillSession(t.session)
	return true
}

// checkSession asks tmux whether the mirrored session is still there, and ends the mirror when it is not.
func (h *host) checkSession(c *tmuxctl.Client) {
	session := h.sessionID()
	if session == "" {
		return
	}
	_ = c.Send(func(r []tmuxctl.Result) {
		if !r[0].Err || h.unanswered(r[0]) {
			return
		}
		h.mu.Lock()
		h.mirror.exited = true
		h.mu.Unlock()
		h.fail(c, errMirrorDone)
	}, tmuxctl.Cmd{"has-session", "-t", session})
}

// unanswered takes an answer that is no word of tmux's: the connection ended before tmux gave one.
// The next connection says what tmux did not.
func (h *host) unanswered(r tmuxctl.Result) bool {
	if !r.Err || r.Error() != tmuxctl.ErrClosed.Error() {
		return false
	}
	h.mu.Lock()
	h.mirror.unsure = true
	h.mu.Unlock()
	return true
}

// errMoved ends the connection of a mirror whose client shows another session. The link attaches to its own again.
var errMoved = errors.New("tmux moved the client to another session")

// movedAway takes a client that tmux moved to another session. The mirror ends when its own session ended.
// A switch-client on the host moves a client too: the session is there, and the next connection shows it again.
func (h *host) movedAway(c *tmuxctl.Client) {
	session := h.sessionID()
	_ = c.Send(func(r []tmuxctl.Result) {
		if !r[0].Err {
			h.fail(c, errMoved)
			return
		}
		if h.unanswered(r[0]) {
			return
		}
		h.mu.Lock()
		h.mirror.exited = true
		h.mu.Unlock()
		h.fail(c, errMirrorDone)
	}, tmuxctl.Cmd{"has-session", "-t", session})
}

// endMirror ends the session of a mirror whose tmux client is done. It runs on a goroutine of its own: closing the
// session closes the link that called it.
func (h *host) endMirror() {
	h.mu.Lock()
	t := h.mirror
	h.mu.Unlock()
	h.logf("%s: tmux ended the mirror of %s", h.cfg.Name, t.target)
	go t.mx.KillSession(t.session)
}
