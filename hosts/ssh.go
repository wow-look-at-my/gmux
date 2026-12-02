// ssh.go holds what a host does about ssh's control master when a connection through it stops answering.

package hosts

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// stopWait bounds the time `ssh -O stop` may take: a master that does not answer is no reason to stop retrying.
const stopWait = 5 * time.Second

// stopMaster tells the control master of an ssh host to take no new channel. The next try then opens a connection
// of its own. The master keeps the channels it has, and goes when they end, so a master of the user's keeps their
// other sessions. A host with no master hears nothing it acts on.
func (h *host) stopMaster() {
	argv := h.cfg.Transport().StopMaster()
	if argv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), stopWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	said := strings.TrimSpace(string(out))
	if err != nil {
		h.logf("%s: %s: %v: %s", h.cfg.Name, strings.Join(argv, " "), err, said)
		return
	}
	h.logf("%s: the control master takes no new channel: %s", h.cfg.Name, said)
}
