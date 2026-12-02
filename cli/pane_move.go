// pane_move.go holds the pane move command.

package cli

import (
	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var moveFlags struct {
	target string
	to     string
	window int
}

var moveCmd = &cobra.Command{
	Use:   "move [flags]",
	Short: "Move a session's pane in focus to another window or session",
	Long: "The pane goes beside the pane in focus of window -w of session --to, or into a new window there.\n" +
		"Its program keeps running, on whatever host it runs.",
	Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		_, err := server.Ask(socket(), server.Request{
			Op: server.OpMove, Target: moveFlags.target, To: moveFlags.to, Window: moveFlags.window,
		})
		return err
	},
}

func init() {
	moveCmd.Flags().StringVarP(&moveFlags.target, "target", "t", "", "session whose pane in focus moves (default: the one used last)")
	moveCmd.Flags().StringVar(&moveFlags.to, "to", "", "session the pane goes to (default: the one it is in)")
	moveCmd.Flags().IntVarP(&moveFlags.window, "window", "w", 0, "window the pane goes to, counted from 1 (default: a new window)")
	paneCmd.AddCommand(moveCmd)
}
