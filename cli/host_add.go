// host_add.go holds the host add command.

package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/hosts"
)

var hostAddFlags struct {
	dest    string
	tmux    string
	session string
	ssh     string
	local   bool
	gmux    bool
	ports   bool
	share   bool
	lend    bool
}

var hostAddCmd = &cobra.Command{
	Use:   "add NAME [flags] [-- COMMAND...]",
	Short: "Name a host: an ssh destination, a command that reaches it, or this machine's tmux",
	Long: `Name a host. A host is reached by ssh, with the options of your ssh config, unless a command
follows --: then the command reaches it, such as docker exec -i box. --local reaches
the tmux of this machine. A name that is not registered is an ssh destination.`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dash := cmd.ArgsLenAtDash()
		if dash > 1 || (dash < 0 && len(args) > 1) {
			return errors.New("a host takes one name; a command that reaches it goes after --")
		}
		h := hosts.Host{
			Name: args[0], Dest: hostAddFlags.dest, Session: hostAddFlags.session, Gmux: hostAddFlags.gmux,
			Tmux: strings.Fields(hostAddFlags.tmux), SSH: strings.Fields(hostAddFlags.ssh), Forwards: hostAddFlags.ports, Share: hostAddFlags.share, Lend: hostAddFlags.lend,
		}
		switch {
		case dash == 1 && hostAddFlags.local:
			return errors.New("a local host takes no command")
		case dash == 1:
			h.Kind, h.Via = "command", args[1:]
		case hostAddFlags.local:
			h.Kind = "local"
		}
		if h.Dest != "" && h.Kind != "" {
			return errors.New("only an ssh host has a destination")
		}
		if err := h.Check(); err != nil {
			return err
		}
		reg, err := loadHosts()
		if err != nil {
			return err
		}
		reg.Put(h)
		if err := reg.Save(hostsFile()); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), hosts.New(hosts.Options{Registry: loadHosts}).Describe(h.Name))
		return nil
	},
}

func init() {
	hostAddCmd.Flags().StringVar(&hostAddFlags.dest, "dest", "", "ssh destination, such as user@example.com; the name when empty")
	hostAddCmd.Flags().StringVar(&hostAddFlags.tmux, "tmux", "", "tmux command on the host, split at spaces, such as \"tmux -L work\"")
	hostAddCmd.Flags().StringVar(&hostAddFlags.session, "session", "", "start of the name of the tmux session gmux makes on the host; gmux when empty")
	hostAddCmd.Flags().BoolVar(&hostAddFlags.local, "local", false, "reach the tmux of this machine")
	hostAddCmd.Flags().StringVar(&hostAddFlags.ssh, "ssh", "", "ssh command, split at spaces, such as \"ssh -F ~/.ssh/work\"")
	hostAddCmd.Flags().BoolVar(&hostAddFlags.gmux, "gmux", false,
		"always keep the programs with the gmux of the host, which is used anyway when the host has one; --tmux is then the gmux command there")
	hostAddCmd.Flags().BoolVar(&hostAddFlags.ports, "forwards", false,
		"open the port forwards and the tunnel that your ssh config has for the host")
	hostAddCmd.Flags().BoolVar(&hostAddFlags.share, "share", false,
		"run on the connection that the ControlMaster of your ssh config has open; with none open, gmux signs in for itself")
	hostAddCmd.Flags().BoolVar(&hostAddFlags.lend, "lend", false,
		"let your own ssh commands run on the connection of gmux, where your ssh config has a ControlMaster; they end with gmux, or when it is upgraded")
	hostCmd.AddCommand(hostAddCmd)
}
