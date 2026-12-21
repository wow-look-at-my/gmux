// ssh.go holds what a host does about ssh's control master when a connection through it stops answering.

package hosts

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/link"
	"github.com/wow-look-at-my/go-tmux/pty"
)

// stopWait bounds the time `ssh -O stop` may take: a master that does not answer is no reason to stop retrying.
const stopWait = 5 * time.Second

// masterWait is the default of Options.MasterWait.
const masterWait = 30 * time.Second

// reachWait bounds the time a connection of its own may take to reach a host whose master gave no answer.
const reachWait = 10 * time.Second

// stopMaster tells the control master of an ssh host to take no new channel, when that master hangs. The next try
// then opens a connection of its own. The master keeps the channels it has, and goes when they end, so a master of
// the user's keeps their other sessions. A host with no master hears nothing it acts on.
func (h *host) stopMaster() {
	t := h.cfg.Transport()
	argv := t.StopMaster()
	if argv == nil || !h.masterHangs(t) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), stopWait)
	defer cancel()
	out, err := pty.Combined(exec.CommandContext(ctx, argv[0], argv[1:]...))
	said := strings.TrimSpace(string(out))
	if err != nil {
		h.logf("%s: %s: %v: %s", h.cfg.Name, strings.Join(argv, " "), err, said)
		return
	}
	h.logf("%s: the control master takes no new channel: %s", h.cfg.Name, said)
}

// masterHangs reports whether a new channel to the host got no answer in time while the host answers a connection
// of its own. A master that opens the channel stays: each try after a stop signs in again. A sign-in can ask the
// user for a touch. A channel that is refused at once is no hang either: no master is there, or the master is not
// at fault. A host out of reach is no hang of the master: the master works again when the host is back.
func (h *host) masterHangs(t link.Transport) bool {
	ctx, cancel := context.WithTimeout(context.Background(), h.m.o.MasterWait)
	defer cancel()
	err := t.Knock(ctx)
	switch {
	case err == nil:
		h.logf("%s: a new channel opens with no sign-in, so the control master stays", h.cfg.Name)
		return false
	case ctx.Err() != nil:
		// A network that drops everything looks the same from here.
		reach, cancel := context.WithTimeout(context.Background(), h.m.o.ReachWait)
		defer cancel()
		if t.Reaches(reach) {
			return true
		}
		h.logf("%s: the control master stays: the host gives a connection of its own no answer either", h.cfg.Name)
		return false
	}
	h.logf("%s: no control master hangs: a channel with no sign-in was refused at once: %v", h.cfg.Name, err)
	return false
}
