// server_run.go holds the hidden command a client starts the server with.

package cli

import (
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/pty"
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
		idle, err := idleTime()
		if err != nil {
			return err
		}
		srv := server.New(server.Options{
			Socket: path, NoStats: serverRunFlags.noStats, HostsFile: hosts.DefaultFile(), Version: Version,
			NoPRs:     os.Getenv(PRsEnv) == "off",
			SSHConfig: hosts.DefaultSSHConfig(), StateFile: server.StatePath(path), Logf: logger.Printf,
			Mux: mux.Config{Term: term, Terminfo: entries, Idle: idle},
		})
		if err := srv.Listen(); err != nil {
			// A second server started in the same moment has nothing to do: the first one answers.
			if errors.Is(err, server.ErrRunning) {
				return nil
			}
			return err
		}
		logger.Printf("listening on %s", path)
		shield(logger.Printf)
		if group, err := pty.OwnGroup(); err == nil {
			logger.Printf("the server and each pane have a control group of their own in %s", group)
		} else if !errors.Is(err, pty.ErrNoGroups) {
			// A system with no control groups, a Mac, has no such killer.
			logger.Printf("a killer that takes a whole control group takes the server with the panes: %v", err)
		}
		return srv.Serve()
	},
}

// shield asks the out-of-memory killer of the host to pass the server over, and says in the log what it got.
func shield(logf func(string, ...any)) {
	score, shielded, ok := pty.Shield()
	switch {
	case !ok:
	case shielded, shieldSelf():
		logf("the out-of-memory killer passes this server over")
	default:
		logf("the out-of-memory killer counts this server at %d, and takes the programs of its panes first. gmux server shield makes it pass this server and every later one over", score)
	}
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

// PRsEnv names the variable that keeps the server from asking GitHub about pull requests, when it is "off".
const PRsEnv = "GMUX_PRS"

// IdleEnv names the variable that sets how long a client goes with no input before it stops sizing its session.
const IdleEnv = "GMUX_IDLE"

// idleTime is the Idle of the server's multiplexer: IdleEnv as a Go duration, or mux.DefaultIdle when it is unset.
// Zero lets every client size its session.
func idleTime() (time.Duration, error) {
	value := os.Getenv(IdleEnv)
	if value == "" {
		return mux.DefaultIdle, nil
	}
	idle, err := time.ParseDuration(value)
	if err != nil || idle < 0 {
		return 0, fmt.Errorf("%s=%q is not a duration of zero or more, such as 2m or 0", IdleEnv, value)
	}
	return idle, nil
}

func init() {
	serverRunCmd.Flags().StringVar(&serverRunFlags.socket, "socket", "", "path to listen on")
	serverRunCmd.Flags().BoolVar(&serverRunFlags.noStats, "no-stats", false, "leave the host's load off the bars")
	serverCmd.AddCommand(serverRunCmd)
}
