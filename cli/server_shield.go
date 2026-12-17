// server_shield.go holds the server shield command.

package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/server"
)

// asRoot runs a command as root on the terminal of this command, so that sudo can ask for a password. A test
// replaces it.
var asRoot = func(argv ...string) error {
	if os.Getuid() != 0 {
		argv = append([]string{"sudo"}, argv...)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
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

var serverShieldCmd = &cobra.Command{
	Use:   "shield",
	Short: "Make Linux's out-of-memory killer never take the running server",
	Long: `Make Linux's out-of-memory killer never take the running server. Only root may tell the kernel that, so the
command runs sudo, which can ask for your password. The server keeps it across every upgrade, until it ends. The
programs in the panes stay the first ones the killer takes.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		pid, score, err := serverScore()
		if err != nil {
			return err
		}
		if score != pty.Floor {
			floor := strconv.Itoa(pty.Floor)
			if err := asRoot("sh", "-c", "echo "+floor+" > "+pty.ScoreFile(pid)); err != nil {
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
		return nil
	},
}

func init() { serverCmd.AddCommand(serverShieldCmd) }
