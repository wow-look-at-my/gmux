// server_control.go holds the server control command: what a gmux on another host runs here to keep its programs
// on this host's server.

package cli

import (
	"io"
	"os"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var controlServerCmd = &cobra.Command{
	Use:    "control",
	Short:  "Speak control mode on stdin and stdout to the server, starting it if none runs",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE: func(*cobra.Command, []string) error {
		if err := start(socket()); err != nil {
			return err
		}
		conn, err := server.Dial(socket())
		if err != nil {
			return err
		}
		defer conn.Close()
		if err := server.WriteMessage(conn, server.Request{Op: server.OpControl}); err != nil {
			return err
		}
		go func() {
			// The far side's end of input ends the session: the server sees the connection close.
			_, _ = io.Copy(conn, os.Stdin)
			_ = conn.CloseWrite()
		}()
		_, err = io.Copy(os.Stdout, conn)
		return err
	},
}

func init() { serverCmd.AddCommand(controlServerCmd) }
