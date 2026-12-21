// shield_offer.go has an attach ask root for the helper one time, on a machine where no package installed it.

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/spf13/cobra"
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
	if pid, score, err := serverScore(); err != nil || shielded(pid, score) {
		return
	}
	// The file names the helper the user was asked about. A helper that does more is a new question.
	asked, about := askedPath(), strconv.Itoa(shieldMoves)
	if data, err := os.ReadFile(asked); err == nil && string(data) == about {
		return
	}
	out := cmd.ErrOrStderr()
	if err := os.MkdirAll(filepath.Dir(asked), 0o700); err != nil {
		return
	}
	if err := os.WriteFile(asked, []byte(about), 0o600); err != nil {
		// With no record the next attach asks again, so this does not ask.
		return
	}
	fmt.Fprintln(out, "gmux: root is asked one time, so that nothing on Linux ends the server and all its sessions at once.")
	fmt.Fprintln(out, "gmux: `gmux server shield --remove` takes that back.")
	if err := shieldServer(out, true); err != nil {
		fmt.Fprintf(out, "gmux: the server stays as it was: %v\ngmux: `gmux server shield` asks again.\n", err)
	}
}
