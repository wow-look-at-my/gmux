// session_mirror.go holds the session mirror command.

package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var mirrorFlags struct{ target, host string }

var mirrorCmd = &cobra.Command{
	Use:   "mirror",
	Short: "Show a tmux session of another host in a new session, without attaching",
	Long: `Show a tmux session of another host in a new session, with tmux's own windows and splits, and print
the new session's name. Killing the new session detaches from the tmux session, which keeps running.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if mirrorFlags.host == "" || mirrorFlags.target == "" {
			return errors.New("name the host with --host and its tmux session with -t")
		}
		if err := start(socket()); err != nil {
			return err
		}
		resp, err := server.Ask(socket(), server.Request{Op: server.OpMirror, Host: mirrorFlags.host, Target: mirrorFlags.target})
		if err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), resp.Session)
		return nil
	},
}

func init() {
	mirrorCmd.Flags().StringVarP(&mirrorFlags.target, "target", "t", "", "tmux session to show")
	mirrorCmd.Flags().StringVarP(&mirrorFlags.host, "host", "H", "", "host the tmux session runs on")
	sessionCmd.AddCommand(mirrorCmd)
}
