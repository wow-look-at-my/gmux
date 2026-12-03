// host_mirror.go holds the host mirror command.

package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var hostMirrorCmd = &cobra.Command{
	Use:   "mirror NAME",
	Short: "Reach a host and show every tmux session it has",
	Long: `Reach a host and show each of its tmux sessions here, with tmux's own windows and splits. The windows
join the window row of every attached terminal. A name that is not registered is an ssh destination. The
command prints the name of each session it made, and makes none for a tmux session that already shows.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := start(socket()); err != nil {
			return err
		}
		resp, err := server.Ask(socket(), server.Request{Op: server.OpMirrorAll, Host: args[0]})
		if resp.Output != "" {
			fmt.Fprintln(cmd.OutOrStdout(), resp.Output)
		}
		return err
	},
}

func init() { hostCmd.AddCommand(hostMirrorCmd) }
