// host_connect.go holds the host connect command.

package cli

import (
	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var hostConnectCmd = &cobra.Command{
	Use:   "connect NAME",
	Short: "Reach a host now, or try again at once",
	Args:  cobra.ExactArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		if err := start(socket()); err != nil {
			return err
		}
		_, err := server.Ask(socket(), server.Request{Op: server.OpConnect, Target: args[0]})
		return err
	},
}

func init() { hostCmd.AddCommand(hostConnectCmd) }
