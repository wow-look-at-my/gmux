// session_list.go holds the session list command.

package cli

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/server"
)

var listCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "List the sessions of the server",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if listHost != "" {
			// The sessions of another host, which session attach --host or session mirror shows.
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
		if listNames {
			return printNames(cmd)
		}
		resp, err := server.Ask(socket(), server.Request{Op: server.OpList, All: listAll})
		if err != nil {
			return err
		}
		if listJSON {
			if resp.Output != "" {
				fmt.Fprintln(cmd.ErrOrStderr(), resp.Output)
			}
			return printJSON(cmd.OutOrStdout(), resp.Sessions, []server.SessionLine{})
		}
		for _, s := range resp.Sessions {
			if s.Remote {
				fmt.Fprintf(cmd.OutOrStdout(), "%s @%s (not attached here)\n", s.Name, s.Host)
				continue
			}
			line := fmt.Sprintf("%s: %d windows (created %s) [%dx%d]", s.Name, s.Windows,
				time.Unix(s.Created, 0).Format("Mon Jan _2 15:04:05 2006"), s.Cols, s.Rows)
			if s.Attached > 0 {
				line += " (attached)"
			}
			if s.Host != "" {
				line += " @" + s.Host
			}
			fmt.Fprintln(cmd.OutOrStdout(), line)
		}
		// A host that did not list its sessions says why.
		if resp.Output != "" {
			fmt.Fprintln(cmd.ErrOrStderr(), resp.Output)
		}
		return nil
	},
}

// printNames prints the name of each session a user made here, a line each. A
// gmux on another host lists this host's sessions with it. A mirror is a
// session of another host, and is left out: servers that show the mirrors of
// each other never stop making more.
func printNames(cmd *cobra.Command) error {
	resp, err := server.Ask(socket(), server.Request{Op: server.OpList})
	if errors.Is(err, server.ErrNoServer) {
		return nil
	}
	if err != nil {
		return err
	}
	if listUnless != "" && listUnless == resp.Server {
		return nil
	}
	for _, s := range resp.Sessions {
		if !s.Kept && s.Host == "" {
			fmt.Fprintln(cmd.OutOrStdout(), s.Name)
		}
	}
	return nil
}

var (
	listHost  string
	listAll   bool
	listNames bool
	listJSON  bool
	// listUnless is the server that asks for the names.
	listUnless string
)

func init() {
	listCmd.Flags().StringVar(&listUnless, hosts.UnlessFlag, "", "with --names, print nothing when this is the server that runs here")
	_ = listCmd.Flags().MarkHidden(hosts.UnlessFlag)
	listCmd.Flags().StringVarP(&listHost, "host", "H", "", "list the sessions of this host instead")
	listCmd.Flags().BoolVarP(&listAll, "all", "a", false, "add the sessions of every host that is up")
	listCmd.Flags().BoolVar(&listNames, "names", false, "print only the names of the sessions a user made here, and nothing when no server runs")
	listCmd.Flags().BoolVar(&listJSON, "json", false, "print the sessions as JSON")
	sessionCmd.AddCommand(listCmd)
}
