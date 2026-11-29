// server_run.go holds the hidden command a client starts the server with.

package cli

import (
	"errors"
	"log"
	"os"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/server"
	"github.com/wow-look-at-my/go-tmux/terminfo"
)

var serverRunFlags struct {
	socket  string
	noStats bool
}

var serverRunCmd = &cobra.Command{
	Use:    "run",
	Short:  "Run the server in the foreground",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		logger := log.New(cmd.ErrOrStderr(), "", log.LstdFlags)
		path := serverRunFlags.socket
		if path == "" {
			path = socket()
		}
		term, entries := paneTerm(logger.Printf)
		srv := server.New(server.Options{
			Socket: path, NoStats: serverRunFlags.noStats, HostsFile: hosts.DefaultFile(),
			SSHConfig: hosts.DefaultSSHConfig(), StateFile: server.StatePath(path), Logf: logger.Printf,
			Mux: mux.Config{Term: term, Terminfo: entries},
		})
		if err := srv.Listen(); err != nil {
			// A second server started in the same moment has nothing to do: the first one answers.
			if errors.Is(err, server.ErrRunning) {
				return nil
			}
			return err
		}
		logger.Printf("listening on %s", path)
		return srv.Serve()
	},
}

// installEntry builds the richer terminfo entry and returns its directory. A test replaces it.
var installEntry = terminfo.Install

// TermEnv names the variable that sets the TERM of every pane.
const TermEnv = "GMUX_TERM"

// paneTerm is the TERM a pane's program sees, and the directory a program on this machine reads the entry from.
// The TERM is one every host has, so a program on a host gmux only reaches still starts. A TERM the user set
// stands alone. An empty directory leaves the host's own entry, and the log says why.
func paneTerm(logf func(string, ...any)) (term, entries string) {
	if term := os.Getenv(TermEnv); term != "" {
		return term, ""
	}
	dir, err := installEntry()
	if err != nil {
		logf("panes read the %s entry of this host as it is, because gmux could not add to it: %v", terminfo.Name, err)
		return terminfo.Name, ""
	}
	return terminfo.Name, dir
}

func init() {
	serverRunCmd.Flags().StringVar(&serverRunFlags.socket, "socket", "", "path to listen on")
	serverRunCmd.Flags().BoolVar(&serverRunFlags.noStats, "no-stats", false, "leave the host's load off the bars")
	serverCmd.AddCommand(serverRunCmd)
}
