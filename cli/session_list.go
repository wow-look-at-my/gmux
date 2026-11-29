// session_list.go holds the session list command.

package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var listCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "List the sessions of the server",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if listHost != "" {
			// The tmux sessions of another host, which session attach --host or session mirror shows.
			if err := start(socket()); err != nil {
				return err
			}
			resp, err := server.Ask(socket(), server.Request{Op: server.OpRemoteSessions, Host: listHost})
			if err != nil {
				return err
			}
			if resp.Output != "" {
				fmt.Fprintln(cmd.OutOrStdout(), resp.Output)
			}
			return nil
		}
		resp, err := server.Ask(socket(), server.Request{Op: server.OpList})
		if err != nil {
			return err
		}
		for _, s := range resp.Sessions {
			line := fmt.Sprintf("%s: %d windows (created %s) [%dx%d]", s.Name, s.Windows,
				time.Unix(s.Created, 0).Format("Mon Jan _2 15:04:05 2006"), s.Cols, s.Rows)
			if s.Attached > 0 {
				line += " (attached)"
			}
			fmt.Fprintln(cmd.OutOrStdout(), line)
		}
		return nil
	},
}

var listHost string

func init() {
	listCmd.Flags().StringVarP(&listHost, "host", "H", "", "list the tmux sessions of this host instead")
	sessionCmd.AddCommand(listCmd)
}
