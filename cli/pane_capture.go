// pane_capture.go holds the pane capture command.

package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

// everyLine is more lines than a pane keeps, so a capture of that many is the whole history.
const everyLine = 1 << 20

var captureTarget string

var captureFlags struct {
	history int
	all     bool
}

var captureCmd = &cobra.Command{
	Use:   "capture",
	Short: "Print the text on a pane",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		history := captureFlags.history
		if captureFlags.all {
			// A count past the history is all of it, which the pane clamps to what it holds.
			history = everyLine
		}
		resp, err := server.Ask(socket(), server.Request{Op: server.OpCapture, Target: captureTarget, History: max(history, 0)})
		if err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), resp.Output)
		return nil
	},
}

func init() {
	captureCmd.Flags().StringVarP(&captureTarget, "target", "t", "", "pane to read: SESSION, SESSION:WINDOW or %PANE (default: the session used last)")
	captureCmd.Flags().IntVar(&captureFlags.history, "history", 0, "add this many lines of the text above the screen")
	captureCmd.Flags().BoolVar(&captureFlags.all, "all", false, "add all the text above the screen")
	// tmux prints with -p and fills a buffer without it. This command always prints.
	captureCmd.Flags().BoolP("print", "p", true, "print the text (always on)")
	paneCmd.AddCommand(captureCmd)
}
