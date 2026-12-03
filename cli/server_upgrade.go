// server_upgrade.go holds the server upgrade command.

package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var serverUpgradeFlags struct{ to string }

var serverUpgradeCmd = &cobra.Command{
	Use:   "upgrade",
	Short: "Make the running server replace itself with this gmux, and keep every session",
	Long: `Make the running server replace itself with this gmux. Every session stays, with its programs, its
screens and its history. An attached terminal blinks and shows its session again. Run it after you install a new
gmux. An attach from a gmux of another release does the same by itself.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if err := upgrade(serverUpgradeFlags.to); err != nil {
			return err
		}
		resp, err := server.Ask(socket(), server.Request{Op: server.OpVersion})
		if err != nil {
			return err
		}
		version := resp.Output
		if version == "" {
			version = "a build with no release"
		}
		fmt.Fprintf(cmd.OutOrStdout(), "the server runs %s now\n", version)
		return nil
	},
}

func init() {
	serverUpgradeCmd.Flags().StringVar(&serverUpgradeFlags.to, "to", "", "the gmux to run (default: this one)")
	serverCmd.AddCommand(serverUpgradeCmd)
}
