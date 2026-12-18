// shield_offer.go has an attach ask root for the helper one time, on a machine where no package installed it.

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/server"
)

// ShieldEnv names the variable that keeps an attach from asking root for the helper, when it is "off".
const ShieldEnv = "GMUX_SHIELD"

// The seams a test replaces: whether a person is at the terminal, and whether root can be asked at all.
var (
	atTerminal = func() bool {
		info, err := os.Stdin.Stat()
		return err == nil && info.Mode()&os.ModeCharDevice != 0
	}
	rootInReach = func() bool {
		_, err := exec.LookPath("sudo")
		return err == nil || os.Getuid() == 0
	}
)

// askedPath is the file that says an attach asked for the helper. It is beside the state of the server.
func askedPath() string {
	return filepath.Join(filepath.Dir(server.StatePath(socket())), "shield-asked")
}

// offerShield asks root for the helper before an attach, so the killer never takes the server. It asks one time
// for each user: an answer of no stands, and `gmux server shield` is the way to ask again.
func offerShield(cmd *cobra.Command) {
	if os.Getenv(ShieldEnv) == "off" || shieldInstalled() || !atTerminal() || !rootInReach() {
		return
	}
	if _, score, err := serverScore(); err != nil || score == pty.Floor {
		return
	}
	asked := askedPath()
	if _, err := os.Stat(asked); err == nil {
		return
	}
	out := cmd.ErrOrStderr()
	if err := os.MkdirAll(filepath.Dir(asked), 0o700); err != nil {
		return
	}
	if err := os.WriteFile(asked, nil, 0o600); err != nil {
		// With no record the next attach asks again, so this does not ask.
		return
	}
	fmt.Fprintln(out, "gmux: root is asked one time, so that Linux's out-of-memory killer never takes the server.")
	fmt.Fprintln(out, "gmux: `gmux server shield --remove` takes that back.")
	if err := shieldServer(out, true); err != nil {
		fmt.Fprintf(out, "gmux: the server stays as it was: %v\ngmux: `gmux server shield` asks again.\n", err)
	}
}
