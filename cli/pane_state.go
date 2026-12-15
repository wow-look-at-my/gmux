// pane_state.go holds the pane state command.

package cli

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/client"
	"github.com/wow-look-at-my/go-tmux/server"
)

// paneEnv names the variable a pane's program reads the id of its pane from.
const paneEnv = "GMUX_PANE"

var paneStateFlags struct {
	target string
	pane   int
	hold   bool
	note   string
}

var paneStateCmd = &cobra.Command{
	Use:   "state [idle|working|waiting|asking]",
	Short: "Say what the program in a pane does, or print it",
	Long: "A program says what it does, and gmux shows it on the pane's tab: working, waiting for what its user says\n" +
		"next, or asking a question in the middle of its work. A pane that waits or asks is in the list of the panes\n" +
		"that wait, which ctrl+b a goes through. idle takes the pane off it. With no status the command prints one.\n\n" +
		"Inside a pane the command acts on that pane, so a hook of the program can run it as it is.\n" +
		"A program that speaks the program status protocol of its terminal, OSC 7501, needs none of this.",
	Args:      cobra.MaximumNArgs(1),
	ValidArgs: []string{"idle", "working", "waiting", "asking"},
	RunE: func(cmd *cobra.Command, args []string) error {
		// The time is read first: a report that started earlier is the older one, however late it arrives.
		req := server.Request{Op: server.OpPaneState, Target: paneStateFlags.target, Stamp: time.Now().UnixNano()}
		path := socket()
		req.Pane = paneStateFlags.pane
		if inside := os.Getenv(client.NestEnv); inside != "" && req.Pane == 0 && req.Target == "" {
			// The program of a pane talks to the server that holds the pane, about the pane.
			id, err := strconv.Atoi(os.Getenv(paneEnv))
			if err != nil {
				return fmt.Errorf("$%s names no pane: %q", paneEnv, os.Getenv(paneEnv))
			}
			req.Pane = id
			if socketPath == "" && socketName == "" {
				path = inside
			}
		}
		if len(args) > 0 {
			req.Status, req.Hold, req.Note = args[0], paneStateFlags.hold, paneStateFlags.note
		}
		resp, err := server.Ask(path, req)
		if err != nil {
			return err
		}
		if len(args) == 0 {
			fmt.Fprintln(cmd.OutOrStdout(), resp.Output)
		}
		return nil
	},
}

func init() {
	flags := paneStateCmd.Flags()
	flags.StringVarP(&paneStateFlags.target, "target", "t", "", "session whose active pane is meant (default: the pane the command runs in)")
	flags.IntVarP(&paneStateFlags.pane, "pane", "p", 0, "id of the pane, as its program reads it from $GMUX_PANE")
	flags.BoolVar(&paneStateFlags.hold, "hold", false, "with working: a step starts that can take long with nothing drawn")
	flags.StringVar(&paneStateFlags.note, "note", "", "what the program waits for, shown in the list")
	paneCmd.AddCommand(paneStateCmd)
}
