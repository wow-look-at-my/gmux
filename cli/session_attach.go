// session_attach.go holds the session attach command.

package cli

import (
	"errors"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var attachFlags struct{ target, host string }

var attachCmd = &cobra.Command{
	Use:   "attach",
	Short: "Attach this terminal to a running session, or to a session on another host",
	Long: `Attach this terminal to a running session. With --host, -t names a session on that host, of its gmux or its tmux:
gmux shows it as it is, with the windows and splits it has there, and detaching leaves it running there.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if attachFlags.host != "" {
			if attachFlags.target == "" {
				return errors.New("--host needs -t, the session to show")
			}
			if err := start(socket()); err != nil {
				return err
			}
		}
		return attach(cmd, server.Request{Target: attachFlags.target, Host: attachFlags.host})
	},
}

func init() {
	attachCmd.Flags().StringVarP(&attachFlags.target, "target", "t", "", "session to attach to (default: the one used last)")
	attachCmd.Flags().StringVarP(&attachFlags.host, "host", "H", "", "host whose session -t names")
	sessionCmd.AddCommand(attachCmd)
}
