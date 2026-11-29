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
		srv := server.New(server.Options{
			Socket: path, NoStats: serverRunFlags.noStats, HostsFile: hosts.DefaultFile(),
			SSHConfig: hosts.DefaultSSHConfig(), StateFile: server.StatePath(path), Logf: logger.Printf,
			Mux: mux.Config{Term: paneTerm(logger.Printf)},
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

// installEntry puts gmux's terminfo entry in the user's database. A test replaces it.
var installEntry = terminfo.Install

// TermEnv names the variable that sets the TERM of every pane, for a host where gmux's own entry is no use.
const TermEnv = "GMUX_TERM"

// paneTerm is the TERM a pane's program sees: what the user set, else gmux's own entry once it is installed. A
// host where it cannot be installed gets the entry every host has, and the log says why.
func paneTerm(logf func(string, ...any)) string {
	if term := os.Getenv(TermEnv); term != "" {
		return term
	}
	name, err := installEntry()
	if err != nil {
		logf("panes get TERM=%s, because the %s entry is not installed: %v", mux.DefaultTerm, terminfo.Name, err)
		return mux.DefaultTerm
	}
	return name
}

func init() {
	serverRunCmd.Flags().StringVar(&serverRunFlags.socket, "socket", "", "path to listen on")
	serverRunCmd.Flags().BoolVar(&serverRunFlags.noStats, "no-stats", false, "leave the host's load off the bars")
	serverCmd.AddCommand(serverRunCmd)
}
