// pane_float.go holds the pane float command.

package cli

import (
	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var floatFlags struct {
	target string
	dir    string
	host   string
}

var floatCmd = &cobra.Command{
	Use:   "float [flags] [-- command...]",
	Short: "Start a program in a new pane that floats over a session's window",
	Long: "The pane floats over the tiled panes of the session's active window, and takes the focus.\n" +
		"With no host it runs where the pane in focus runs.",
	RunE: func(_ *cobra.Command, args []string) error {
		_, err := server.Ask(socket(), server.Request{
			Op: server.OpFloat, Target: floatFlags.target, Dir: floatFlags.dir, Host: floatFlags.host, Command: args,
		})
		return err
	},
}

func init() {
	floatCmd.Flags().StringVarP(&floatFlags.target, "target", "t", "", "session to float the pane over (default: the one used last)")
	floatCmd.Flags().StringVarP(&floatFlags.dir, "dir", "c", "", "working directory of the program")
	floatCmd.Flags().StringVarP(&floatFlags.host, "host", "H", "", "host the program runs on")
	paneCmd.AddCommand(floatCmd)
}
