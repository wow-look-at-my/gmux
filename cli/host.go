// host.go holds the host command, the group of the commands about the hosts that programs run on.

package cli

import "github.com/wow-look-at-my/go-tmux/hosts"

var hostCmd = group("host", "Name the hosts programs run on, and reach them")

func init() { root.AddCommand(hostCmd) }

// hostsFile is the file of the hosts the user named.
func hostsFile() string { return hosts.DefaultFile() }

// loadHosts reads the hosts the user named.
func loadHosts() (hosts.Registry, error) { return hosts.Load(hostsFile()) }
