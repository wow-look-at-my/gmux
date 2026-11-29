// pane_share.go holds the pane share command.

package cli

import (
	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var shareFlags struct {
	target string
	to     string
	window int
}

var shareCmd = &cobra.Command{
	Use:   "share [flags]",
	Short: "Show a session's pane in focus in another window or session too",
	Long: "The pane shows beside the pane in focus of window -w of session --to, or in a new window there, and stays\n" +
		"where it was. One program runs: keys typed in either place reach it, and both show what it draws.",
	Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		_, err := server.Ask(socket(), server.Request{
			Op: server.OpShare, Target: shareFlags.target, To: shareFlags.to, Window: shareFlags.window,
		})
		return err
	},
}

func init() {
	shareCmd.Flags().StringVarP(&shareFlags.target, "target", "t", "", "session whose pane in focus is shown (default: the one used last)")
	shareCmd.Flags().StringVar(&shareFlags.to, "to", "", "session that shows it too (default: the one it is in)")
	shareCmd.Flags().IntVarP(&shareFlags.window, "window", "w", 0, "window that shows it, counted from 1 (default: a new window)")
	paneCmd.AddCommand(shareCmd)
}
