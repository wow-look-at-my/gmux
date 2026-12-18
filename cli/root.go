// Package cli is the gmux command line: one file per command, each registering itself.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/wow-look-at-my/go-tmux/client"
	"github.com/wow-look-at-my/go-tmux/server"
	"github.com/wow-look-at-my/tml/term"
)

var (
	socketPath string
	socketName string
)

var root = &cobra.Command{
	Use:   "gmux",
	Short: "A terminal multiplexer with status bars that take the mouse",
	Long: "gmux keeps terminal sessions running on a server and attaches terminals to them.\n" +
		"With no command it starts a new session and attaches to it.",
	SilenceUsage:  true,
	SilenceErrors: true,
	Args:          cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return createAndAttach(cmd, server.Request{})
	},
}

func init() {
	root.PersistentFlags().StringVarP(&socketPath, "socket-path", "S", "", "path of the server socket")
	root.PersistentFlags().StringVarP(&socketName, "socket-name", "L", "", "name of the server socket in the default directory")
}

// group makes a command that only holds other commands. A word after it that names none of them is an error.
func group(use, short string) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
}

// The seams a test replaces: where the terminal comes from, and how a server is started.
var (
	terminal = func() client.Terminal { return client.Terminal{In: os.Stdin, Out: os.Stdout} }
	// executable is the path of this program, which an upgrade names.
	executable = os.Executable
	start      = func(socket string) error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		return client.Start(socket, exe)
	}
)

// Execute runs the command line and reports the process's exit code.
func Execute(args []string, stdout, stderr io.Writer) int {
	reset(root)
	root.Version = Version
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(stderr, "gmux:", err)
		return 1
	}
	return 0
}

// reset puts every flag back to its default, so a second Execute in one process starts clean.
func reset(cmd *cobra.Command) {
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		_ = flag.Value.Set(flag.DefValue)
		flag.Changed = false
	})
	for _, sub := range cmd.Commands() {
		reset(sub)
	}
}

// socket is the path of the server this invocation talks to.
func socket() string { return server.SocketPath(socketPath, socketName) }

// errNested is what an attach from inside a session reports.
var errNested = errors.New("this terminal is already inside a gmux session; unset $GMUX to nest one anyway")

// attach hands the terminal to the server and prints why it came back.
func attach(cmd *cobra.Command, req server.Request) error {
	if os.Getenv(client.NestEnv) != "" {
		return errNested
	}
	// GMUX_THEME fixes the bars to light or dark. Without it they follow the terminal.
	theme := os.Getenv("GMUX_THEME")
	req.Light, req.FixedTheme = theme == "light", theme == "light" || theme == "dark"
	// The server draws on this terminal, and reads what it can show from this environment: its colours most of all.
	if req.Env == nil {
		req.Env = os.Environ()
	}
	follow(cmd)
	offerShield(cmd)
	resp, err := client.Attach(socket(), req, terminal())
	for err == nil && resp.Exit == server.ExitRestart {
		// The server replaced itself with another gmux. Its socket stayed open, and the session is still there.
		again := req
		if resp.Session != "" {
			// The attach reached a session. An attach that came as the server changed is sent again as it was.
			again = server.Request{Target: resp.Session, Light: req.Light, FixedTheme: req.FixedTheme, Env: req.Env}
		}
		resp, err = client.Attach(socket(), again, terminal())
		if err != nil && resp.Session == "" && again.Target != "" {
			// The session ended as the server changed. The terminal shows the one that was used last.
			again.Target = ""
			resp, err = client.Attach(socket(), again, terminal())
		}
		if err != nil {
			return fmt.Errorf("the server replaced itself, and the terminal did not come back to a session: %w", err)
		}
	}
	if err != nil {
		return err
	}
	switch resp.Exit {
	case server.ExitDetached:
		fmt.Fprintf(cmd.OutOrStdout(), "[detached (from session %s)]\n", resp.Session)
	case server.ExitClosed:
		fmt.Fprintln(cmd.OutOrStdout(), "[server exited]")
	default:
		fmt.Fprintln(cmd.OutOrStdout(), "[exited]")
	}
	return nil
}

// follow makes a server of another release replace itself with this gmux before the attach. The sessions stay.
// A build that is no release follows nothing, and neither does a server that does not say its release.
func follow(cmd *cobra.Command) {
	if cmd.Root().Version == "" {
		return
	}
	resp, err := server.Ask(socket(), server.Request{Op: server.OpVersion})
	if err != nil || resp.Output == "" || resp.Output == cmd.Root().Version {
		return
	}
	if err := upgrade(""); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "gmux: the server stays on %s: %v\n", resp.Output, err)
	}
}

// upgrade makes the server replace itself with this gmux, and waits until the next server answers.
func upgrade(exe string) error {
	if exe == "" {
		self, err := executable()
		if err != nil {
			return err
		}
		exe = self
	}
	if _, err := server.Ask(socket(), server.Request{Op: server.OpUpgrade, Exe: exe}); err != nil {
		return err
	}
	// The socket stays open through the change, so this waits for the next server, or for this after a failure.
	deadline := time.Now().Add(upgradeWait)
	for {
		_, err := server.Ask(socket(), server.Request{Op: server.OpVersion})
		if !errors.Is(err, server.ErrDropped) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(upgradeRetry)
	}
}

const (
	// upgradeWait is how long an upgrade waits for a server that answers.
	upgradeWait = 10 * time.Second
	// upgradeRetry is the time between a dropped question and the next.
	upgradeRetry = 20 * time.Millisecond
)

// describe fills in what a new session takes from the place the command runs: the environment. The directory, and
// the size of the terminal when there is one.
func describe(req server.Request) server.Request {
	req.Env = os.Environ()
	// The directory here means nothing on another host, where the program starts where tmux puts it.
	if req.Dir == "" && req.Host == "" {
		req.Dir, _ = os.Getwd()
	}
	if cols, rows, err := term.Size(terminal().Out); err == nil {
		req.Cols, req.Rows = cols, max(1, rows-2)
	}
	return req
}

// createAndAttach starts a session and attaches to it, starting the server when none runs.
func createAndAttach(cmd *cobra.Command, req server.Request) error {
	if os.Getenv(client.NestEnv) != "" {
		return errNested
	}
	if err := start(socket()); err != nil {
		return err
	}
	req = describe(req)
	req.Create = true
	return attach(cmd, req)
}
