// host_remove.go holds the host remove command.

package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

var hostRemoveCmd = &cobra.Command{
	Use:     "remove NAME",
	Aliases: []string{"rm"},
	Short:   "Forget a host. Its programs keep running there",
	Args:    cobra.ExactArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		reg, err := loadHosts()
		if err != nil {
			return err
		}
		if !reg.Remove(args[0]) {
			return fmt.Errorf("no host is named %s", args[0])
		}
		return reg.Save(hostsFile())
	},
}

func init() { hostCmd.AddCommand(hostRemoveCmd) }
