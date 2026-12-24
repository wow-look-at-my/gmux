// server_control.go holds the server control command: what a gmux on another host runs here to keep its programs
// on this host's server.

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var controlAttach string

var controlServerCmd = &cobra.Command{
	Use:    "control",
	Short:  "Speak control mode on stdin and stdout to the server, starting it if none runs",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if controlAttach == "" {
			if err := start(socket()); err != nil {
				return err
			}
		}
		renew(cmd)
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

// renew makes a server of an older release replace itself with this gmux, and keep every session. The gmux of
// another host runs the newest gmux this host has, so a server that started before an install comes up to it. A
// server of a newer release stays as it is, and so does one that cannot change: its sessions are whole either way.
func renew(cmd *cobra.Command) {
	mine, ok := release(cmd.Root().Version)
	if !ok {
		return
	}
	resp, err := server.Ask(socket(), server.Request{Op: server.OpVersion})
	if err != nil {
		return
	}
	if runs, ok := release(resp.Output); !ok || runs >= mine {
		return
	}
	if err := upgrade(""); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "gmux: the server stays on %s: %v\n", resp.Output, err)
	}
}

// release is the number a version starts with. A build that is no release has none.
func release(version string) (int, bool) {
	digits := version
	if i := strings.IndexFunc(version, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
		digits = version[:i]
	}
	n, err := strconv.Atoi(digits)
	return n, err == nil
}

func init() {
	controlServerCmd.Flags().StringVar(&controlAttach, "attach", "", "show this session as it is, rather than keep programs")
	serverCmd.AddCommand(controlServerCmd)
}
