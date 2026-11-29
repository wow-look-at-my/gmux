// server_kill.go holds the server kill command.

package cli

import (
	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var killServerFlags struct{ keepRemote bool }

var killServerCmd = &cobra.Command{
	Use:   "kill",
	Short: "End the server and every session",
	Long: `End the server and every session. The programs on other hosts end too, unless --keep-remote
is given: then they keep running there, and the next server takes them back into their sessions.`,
	Args: cobra.NoArgs,
	RunE: func(*cobra.Command, []string) error {
		_, err := server.Ask(socket(), server.Request{Op: server.OpKillServer, Keep: killServerFlags.keepRemote})
		return err
	},
}

func init() {
	killServerCmd.Flags().BoolVar(&killServerFlags.keepRemote, "keep-remote", false,
		"leave the programs on other hosts running, for the next server to take back")
	serverCmd.AddCommand(killServerCmd)
}
