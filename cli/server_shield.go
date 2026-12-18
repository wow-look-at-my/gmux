// server_shield.go holds the server shield command, and the helper of root that a server uses when it starts.

package cli

import (
	_ "embed"
	"errors"
	"fmt"
<<<<<<< HEAD
	"io"
=======
>>>>>>> origin/master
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

// shieldScript is the helper root runs. It gives one process of the user who asks the score that is never taken.
//
//go:embed shield.sh
var shieldScript string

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
	return cmd.Run()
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
<<<<<<< HEAD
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
=======
	rule := who.Username + " ALL=(root) NOPASSWD: " + shieldHelper
	line := `umask 022; mkdir -p "$(dirname "$1")" && printf %s "$3" >"$1" && chmod 755 "$1" && ` +
		`printf '%s\n' "$4" >"$2.new" && chmod 440 "$2.new" && visudo -cf "$2.new" >/dev/null && mv "$2.new" "$2"`
	return asRoot(true, "sh", "-c", line, "sh", shieldHelper, shieldRule, shieldScript, rule)
>>>>>>> origin/master
}

// shieldInstalled reports whether the helper of this gmux is in place.
func shieldInstalled() bool {
	data, err := os.ReadFile(shieldHelper)
	return err == nil && string(data) == shieldScript
}

// shieldSelf has the helper of root shield this process, when the user installed it. It asks nobody: a machine
// with no helper hears nothing from sudo.
func shieldSelf() bool {
	if !shieldInstalled() || asRoot(false, shieldHelper, strconv.Itoa(os.Getpid())) != nil {
		return false
	}
	_, shielded, _ := pty.Score()
	return shielded
}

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

<<<<<<< HEAD
// shieldServer has root give the running server the score that is never taken. install puts the helper in place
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
	if score != pty.Floor {
		set := []string{"sh", "-c", shieldScript, "gmux-shield", strconv.Itoa(pid)}
		if shieldInstalled() {
			set = []string{shieldHelper, strconv.Itoa(pid)}
		}
		if err := asRoot(true, set...); err != nil {
			return fmt.Errorf("root did not set the score of the server: %w", err)
		}
		if _, score, err = serverScore(); err != nil {
			return err
		}
		if score != pty.Floor {
			return errors.New("the kernel still counts the server at " + strconv.Itoa(score) + ": this machine lets nobody set its score")
		}
	}
	fmt.Fprintln(out, "the out-of-memory killer never takes the server now")
	if shieldInstalled() {
		fmt.Fprintln(out, "every server you start from now on shields itself")
	}
	return nil
}

var serverShieldFlags struct{ once, remove, system bool }
=======
var serverShieldFlags struct{ once, remove bool }
>>>>>>> origin/master

var serverShieldCmd = &cobra.Command{
	Use:   "shield",
	Short: "Make Linux's out-of-memory killer never take the server",
	Long: `Make Linux's out-of-memory killer never take the server. Only root may tell the kernel that. The command
runs sudo one time, which can ask for your password. It installs a small helper of root, /usr/local/libexec/gmux-shield,
and a sudo rule that lets you run it with no password. It then shields the running server. Every server you start
later shields itself through the helper, and asks nothing. The programs in the panes stay the first ones the killer
takes.

<<<<<<< HEAD
--once installs nothing and shields only the running server. --remove takes the helper and the rule away.
--system is for the install of a package: run as root, it installs the helper with a rule for every user.

The first attach from a terminal asks for this one time. GMUX_SHIELD=off keeps an attach from asking.`,
=======
--once installs nothing and shields only the running server. --remove takes the helper and the rule away.`,
>>>>>>> origin/master
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if serverShieldFlags.remove {
			if err := asRoot(true, "rm", "-f", shieldHelper, shieldRule); err != nil {
				return fmt.Errorf("root did not remove the helper: %w", err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "a server you start from now on asks root for nothing")
			return nil
		}
<<<<<<< HEAD
		if serverShieldFlags.system {
			// The install of a package runs this as root, with no server and no terminal.
			if err := writeShield(everyUser, false); err != nil {
				return fmt.Errorf("the helper is not installed, which takes root: %w", err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "every server on this machine shields itself from now on")
			return nil
		}
		return shieldServer(cmd.OutOrStdout(), !serverShieldFlags.once)
=======
		pid, score, err := serverScore()
		if err != nil {
			return err
		}
		if !serverShieldFlags.once && !shieldInstalled() {
			if err := installShield(); err != nil {
				return fmt.Errorf("root did not install the helper: %w", err)
			}
		}
		if score != pty.Floor {
			set := []string{"sh", "-c", shieldScript, "gmux-shield", strconv.Itoa(pid)}
			if shieldInstalled() {
				set = []string{shieldHelper, strconv.Itoa(pid)}
			}
			if err := asRoot(true, set...); err != nil {
				return fmt.Errorf("root did not set the score of the server: %w", err)
			}
			if _, score, err = serverScore(); err != nil {
				return err
			}
			if score != pty.Floor {
				return errors.New("the kernel still counts the server at " + strconv.Itoa(score) + ": this machine lets nobody set its score")
			}
		}
		fmt.Fprintln(cmd.OutOrStdout(), "the out-of-memory killer never takes the server now")
		if shieldInstalled() {
			fmt.Fprintln(cmd.OutOrStdout(), "every server you start from now on shields itself")
		}
		return nil
>>>>>>> origin/master
	},
}

func init() {
	serverShieldCmd.Flags().BoolVar(&serverShieldFlags.once, "once", false, "install nothing: shield only the running server")
	serverShieldCmd.Flags().BoolVar(&serverShieldFlags.remove, "remove", false, "take away the helper and the sudo rule")
<<<<<<< HEAD
	serverShieldCmd.Flags().BoolVar(&serverShieldFlags.system, "system", false, "as root, install the helper for every user and ask no server")
=======
>>>>>>> origin/master
	serverCmd.AddCommand(serverShieldCmd)
}
