// server_shield.go holds the server shield command, and the helper of root that a server uses when it starts.

package cli

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/server"
)

// shieldScript is the helper root runs. It shields processes of the user who asks.
//
//go:embed shield.sh
var shieldScript string

// shieldMoves is the first helper that moves a process to the root control group. One from before only sets a score.
const shieldMoves = 2

// doesLine is the line of the helper that says what it can do.
var doesLine = regexp.MustCompile(`(?m)^does=([0-9]+)$`)

// helperDoes reads what a helper can do. A helper with no such line only sets a score, and no file does nothing.
func helperDoes(script string) int {
	if script == "" {
		return 0
	}
	if found := doesLine.FindStringSubmatch(script); found != nil {
		does, _ := strconv.Atoi(found[1])
		return does
	}
	return 1
}

// The helper is root's, and the rule lets one user run it through sudo with no password. A test replaces both.
var (
	shieldHelper = "/usr/local/libexec/gmux-shield"
	shieldRule   = "/etc/sudoers.d/gmux-shield"
)

// asRoot runs a command as root. ask lets sudo ask for a password on the terminal of this command. A server has
// no terminal, and never asks. A test replaces it.
var asRoot = func(ask bool, argv ...string) error {
	if os.Getuid() != 0 {
		sudo := []string{"sudo"}
		if !ask {
			sudo = append(sudo, "-n")
		}
		argv = append(sudo, argv...)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	if ask {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	}
	return pty.Run(cmd)
}

// userRule is a name sudo reads as one user.
var userRule = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

// installShield writes the helper and the rule, as root. sudo checks the rule before it takes its place, and reads
// no file of that directory with a dot in its name.
func installShield() error {
	who, err := user.Current()
	if err != nil {
		return err
	}
	if !userRule.MatchString(who.Username) {
		return fmt.Errorf("sudo takes no rule for a user named %q", who.Username)
	}
	return writeShield(who.Username, true)
}

// everyUser is the name sudo reads as each user of the machine.
const everyUser = "ALL"

// writeShield writes the helper, and a rule that lets who run it. The helper shields only a process of its asker.
func writeShield(who string, ask bool) error {
	rule := who + " ALL=(root) NOPASSWD: " + shieldHelper
	line := `umask 022; mkdir -p "$(dirname "$1")" "$(dirname "$2")" && printf %s "$3" >"$1" && chmod 755 "$1" && ` +
		`printf '%s\n' "$4" >"$2.new" && chmod 440 "$2.new" && visudo -cf "$2.new" >/dev/null && mv "$2.new" "$2"`
	return asRoot(ask, "sh", "-c", line, "sh", shieldHelper, shieldRule, shieldScript, rule)
}

// installedDoes is what the helper in place can do. A later gmux uses the helper an earlier one installed.
func installedDoes() int {
	data, _ := os.ReadFile(shieldHelper)
	return helperDoes(string(data))
}

// shieldInstalled reports whether a helper is in place that does all this gmux asks of it.
func shieldInstalled() bool { return installedDoes() >= shieldMoves }

// family is a process and its descendants, as the arguments of the helper.
func family(pid int) []string {
	var pids []string
	for _, member := range pty.Family(pid) {
		pids = append(pids, strconv.Itoa(member))
	}
	return pids
}

// shieldSelf has root shield this process and the programs of its panes: the helper when one is installed, and
// root itself. This happens when this process is root's. It asks nobody: a machine with no helper hears
// nothing from sudo.
func shieldSelf() {
	pids := family(os.Getpid())
	switch {
	case installedDoes() > 0:
		_ = asRoot(false, append([]string{shieldHelper}, pids...)...)
	case os.Getuid() == 0:
		_ = asRoot(false, append([]string{"sh", "-c", shieldScript, "gmux-shield"}, pids...)...)
	}
}

// shielded reports a server that nothing ends from outside.
func shielded(pid, score int) bool { return score == pty.Floor && pty.Stand(pid).Free() }

// serverScore asks the running server for its process id and its score.
func serverScore() (pid, score int, err error) {
	resp, err := server.Ask(socket(), server.Request{Op: server.OpShield})
	if err != nil {
		return 0, 0, err
	}
	words := strings.Fields(resp.Output)
	if len(words) != 2 {
		return 0, 0, fmt.Errorf("the server answered %q, not its process and its score", resp.Output)
	}
	if pid, err = strconv.Atoi(words[0]); err != nil {
		return 0, 0, err
	}
	score, err = strconv.Atoi(words[1])
	return pid, score, err
}

// shieldServer has root shield the running server and the programs of its panes. install puts the helper in place
// first, so each later server shields itself.
func shieldServer(out io.Writer, install bool) error {
	pid, score, err := serverScore()
	if err != nil {
		return err
	}
	if install && !shieldInstalled() {
		if err := installShield(); err != nil {
			return fmt.Errorf("root did not install the helper: %w", err)
		}
	}
	if !shielded(pid, score) {
		before := score
		set := []string{"sh", "-c", shieldScript, "gmux-shield"}
		if shieldInstalled() {
			set = []string{shieldHelper}
		}
		if err := asRoot(true, append(set, family(pid)...)...); err != nil {
			return fmt.Errorf("root did not shield the server: %w", err)
		}
		if _, score, err = serverScore(); err != nil {
			return err
		}
		if score != pty.Floor {
			return errors.New("the kernel still counts the server at " + strconv.Itoa(score) + ": this machine lets nobody set its score")
		}
		if st := pty.Stand(pid); !st.Free() {
			return errors.New("the server is still in the control group " + st.Group + ": this machine lets nobody move it out")
		}
		// The server stood before its panes no longer, so the programs it offered first are ordinary programs now.
		pty.Ease(pty.Family(pid)[1:], before)
	}
	fmt.Fprintln(out, "the out-of-memory killer never takes the server now")
	if pty.Stand(pid).Group != "" {
		fmt.Fprintln(out, "no control group holds the server and its panes now: systemd-oomd ends none of them")
	}
	if shieldInstalled() {
		fmt.Fprintln(out, "every server you start from now on shields itself, and so does every gmux you install later")
	}
	return nil
}

var serverShieldFlags struct{ once, remove, system bool }

var serverShieldCmd = &cobra.Command{
	Use:   "shield",
	Short: "Make nothing on Linux end the server and all its sessions at once",
	Long: `Make nothing on Linux end the server and all its sessions at once. Two things can: the out-of-memory killer of
the kernel, and systemd-oomd, which ends a whole control group with every process in it. Only root keeps both off.

The command runs sudo one time, which can ask for your password. It installs a small helper of root,
/usr/local/libexec/gmux-shield, and a sudo rule that lets you run it with no password. It then shields the running
server: the kernel never takes it, and it moves with the programs of its panes to the root control group, where
systemd-oomd picks nothing and no sign-out ends it. Every server you start later shields itself through the helper,
and asks nothing. A gmux you install later uses the same helper. A program in a pane is an ordinary program to the
killer of the kernel then: it stands before no other program of the machine, and after none.

--once installs nothing and shields only the running server. --remove takes the helper and the rule away.
--system is for the install of a package: run as root, it installs the helper with a rule for every user.

The first attach from a terminal asks for this one time. GMUX_SHIELD=off keeps an attach from asking.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if serverShieldFlags.remove {
			if err := asRoot(true, "rm", "-f", shieldHelper, shieldRule); err != nil {
				return fmt.Errorf("root did not remove the helper: %w", err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "a server you start from now on asks root for nothing")
			return nil
		}
		if serverShieldFlags.system {
			// The install of a package runs this as root, with no server and no terminal.
			if err := writeShield(everyUser, false); err != nil {
				return fmt.Errorf("the helper is not installed, which takes root: %w", err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "every server on this machine shields itself from now on")
			return nil
		}
		return shieldServer(cmd.OutOrStdout(), !serverShieldFlags.once)
	},
}

func init() {
	serverShieldCmd.Flags().BoolVar(&serverShieldFlags.once, "once", false, "install nothing: shield only the running server")
	serverShieldCmd.Flags().BoolVar(&serverShieldFlags.remove, "remove", false, "take away the helper and the sudo rule")
	serverShieldCmd.Flags().BoolVar(&serverShieldFlags.system, "system", false, "as root, install the helper for every user and ask no server")
	serverCmd.AddCommand(serverShieldCmd)
}
