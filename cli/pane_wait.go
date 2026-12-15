// pane_wait.go holds the pane wait command.

package cli

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var paneWaitFlags struct {
	timeout time.Duration
	json    bool
}

var paneWaitCmd = &cobra.Command{
	Use:   "wait [flags] [session...]",
	Short: "Wait until a program rings the bell, asks for a notification or says that it stopped",
	Long: "With no session it waits for a program of any session. It prints SESSION %PANE and what happened: bell,\n" +
		"notify with the text of the notification, or waiting or asking for a program that says so (see pane state).\n" +
		"It fails when --timeout passes first.\n" +
		"A bell from before the command started does not end it: pane list counts the bells of each pane.",
	RunE: func(cmd *cobra.Command, args []string) error {
		resp, err := server.Ask(socket(), server.Request{
			Op: server.OpWait, Targets: args, Timeout: int(paneWaitFlags.timeout / time.Millisecond),
		})
		if err != nil {
			return err
		}
		if paneWaitFlags.json {
			enc := json.NewEncoder(cmd.OutOrStdout())
			return enc.Encode(map[string]any{
				"session": resp.Session, "pane": resp.Pane, "event": resp.Event, "text": resp.Output,
			})
		}
		line := fmt.Sprintf("%s %%%d %s", resp.Session, resp.Pane, resp.Event)
		if resp.Output != "" {
			line += " " + resp.Output
		}
		fmt.Fprintln(cmd.OutOrStdout(), line)
		return nil
	},
}

func init() {
	paneWaitCmd.Flags().DurationVar(&paneWaitFlags.timeout, "timeout", 0, "give up after this long, such as 30s (default: never)")
	paneWaitCmd.Flags().BoolVar(&paneWaitFlags.json, "json", false, "print the event as JSON")
	paneCmd.AddCommand(paneWaitCmd)
}
