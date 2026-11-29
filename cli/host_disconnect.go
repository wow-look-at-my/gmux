// host_disconnect.go holds the host disconnect command.

package cli

import (
	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var hostDisconnectCmd = &cobra.Command{
	Use:   "disconnect NAME",
	Short: "Drop the link to a host. Its programs keep running there, and enter in one of their panes connects again",
	Args:  cobra.ExactArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		_, err := server.Ask(socket(), server.Request{Op: server.OpDisconnect, Target: args[0]})
		return err
	},
}

func init() { hostCmd.AddCommand(hostDisconnectCmd) }
