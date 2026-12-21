// server_control.go holds the server control command: what a gmux on another host runs here to keep its programs
// on this host's server.

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var controlAttach string

var controlServerCmd = &cobra.Command{
	Use:    "control",
	Short:  "Speak control mode on stdin and stdout to the server, starting it if none runs",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE: func(*cobra.Command, []string) error {
		if controlAttach == "" {
			if err := start(socket()); err != nil {
				return err
			}
		}
		conn, err := server.Dial(socket())
		if controlAttach != "" && errors.Is(err, server.ErrNoServer) {
			// The far side reads this as the reason it shows no session. A server that ended took the session with it.
			return fmt.Errorf("the gmux server that held the session %q is gone: no gmux server runs on this host", controlAttach)
		}
		if err != nil {
			return err
		}
		defer conn.Close()
		if err := server.WriteMessage(conn, server.Request{Op: server.OpControl, Target: controlAttach}); err != nil {
			return err
		}
		reader := server.NewReader(conn)
		var resp server.Response
		if err := reader.Read(&resp); err != nil {
			return err
		}
		if resp.Error != "" {
			return errors.New(resp.Error)
		}
		go func() {
			// The far side's end of input ends the session: the server sees the connection close.
			_, _ = io.Copy(conn, os.Stdin)
			_ = conn.CloseWrite()
		}()
		_, err = io.Copy(os.Stdout, reader.Rest())
		return err
	},
}

func init() {
	controlServerCmd.Flags().StringVar(&controlAttach, "attach", "", "show this session as it is, rather than keep programs")
	serverCmd.AddCommand(controlServerCmd)
}
