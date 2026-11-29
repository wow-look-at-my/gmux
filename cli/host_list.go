// host_list.go holds the host list command.

package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/server"
)

var hostListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "List the hosts: how each is reached, and the state of its link",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		resp, err := server.Ask(socket(), server.Request{Op: server.OpHosts})
		lines := strings.Split(resp.Output, "\n")
		if err != nil {
			// With no server, nothing is reached: the registered hosts are all there is to list.
			if !errors.Is(err, server.ErrNoServer) {
				return err
			}
			lines = hosts.New(hosts.Options{Registry: loadHosts}).List()
		}
		for _, line := range lines {
			if line != "" {
				fmt.Fprintln(cmd.OutOrStdout(), line)
			}
		}
		return nil
	},
}

func init() { hostCmd.AddCommand(hostListCmd) }
