// server_start.go holds the server start command.

package cli

import "github.com/spf13/cobra"

var startServerCmd = &cobra.Command{
	Use:   "start",
	Short: "Start the server in the background, if none runs",
	Args:  cobra.NoArgs,
	RunE:  func(*cobra.Command, []string) error { return start(socket()) },
}

func init() { serverCmd.AddCommand(startServerCmd) }
