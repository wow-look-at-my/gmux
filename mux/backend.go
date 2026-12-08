// backend.go holds the seam between a pane and the thing that runs its program.

package mux

import (
	"github.com/wow-look-at-my/go-containers/set"
	"strings"
	"time"
)

// Process is what a pane runs in its foreground.
type Process struct {
	Name, Dir string
	// Job is set when the foreground is known to be a job of the pane's program, not that program itself.
	Job bool
}

// shells are the programs that wait at a prompt, where a pane closes with nothing lost.
var shells = set.Of[string]("sh", "bash", "zsh", "fish", "dash", "ksh", "mksh", "ash",
	"tcsh", "csh", "nu", "elvish", "xonsh", "pwsh")

// Busy reports whether closing the pane would end something that runs. This
// is a job of its shell, or a program that is no shell at its prompt.
func (pr Process) Busy() bool {
	if pr.Name == "" {
		return false
	}
	return pr.Job || !shells.Contains(strings.TrimPrefix(pr.Name, "-"))
}

// Backend is where a pane's program runs. Resize, Close, Release, Process, Host, Key and Answers never wait for
// long: the multiplexer calls them while it holds its lock.
type Backend interface {
	// Write sends input to the program. Only the pane's writer goroutine calls it, with no lock held.
	Write(b []byte) error
	Resize(cols, rows int)
	// Close ends the program.
	Close()
	// Release lets go of the program without ending it, where the backend can. A local program ends.
	Release()
	// Done is closed once the program has ended and all of its output has reached the sink.
	Done() <-chan struct{}
	// Exit is how the program ended. It is valid once Done is closed.
	Exit() (status int, why string)
	Process() Process
	// Host names the machine the program runs on. Empty is this machine.
	Host() string
	// Key names the program on its host, so that a later server can find it again. Empty for a local program.
	Key() string
	// Answers reports whether the pane's screen answers the program's terminal queries.
	Answers() bool
}

// Sink is what a backend tells its pane. A backend calls it while it holds none of its own locks.
type Sink interface {
	// Output is output of the program, in order.
	Output(b []byte)
	// Replace gives the pane a whole new screen, built from a snapshot.
	Replace(snap Snapshot)
	// Link says the state of the connection to the program's host changed.
	Link(info LinkInfo)
	// Wake asks for a frame: the console of the link drew something.
	Wake()
}

// Snapshot is a screen as its host holds it: bytes that a fresh screen of this size reads.
type Snapshot struct {
	Cols, Rows int
	Bytes      []byte
}

// LinkState is the state of the connection between a pane and the host its program runs on.
type LinkState uint8

const (
	// LinkNone is a program on this machine.
	LinkNone LinkState = iota
	// LinkStarting is a host that has not answered yet, and whose first try has not failed.
	LinkStarting
	// LinkUp is a host that answers.
	LinkUp
	// LinkStale is a host that went down, or whose last try failed. The link tries again by itself.
	LinkStale
	// LinkWaiting is a link only the user can move on: the user stopped it, or the connection asks a question.
	LinkWaiting
)

// LinkInfo is what a pane knows about its connection.
type LinkInfo struct {
	Host    string
	State   LinkState
	Since   time.Time
	Message string
	// Prompt is set while the connection asks the user something on its console, such as a password.
	Prompt bool
	// Console is the terminal of the connection, where its prompts and errors show. Nil for a local pane.
	Console Console
}

// Console is the terminal of a connection.
type Console interface {
	Draw(fn func(Frame))
	Input(b []byte)
}

// LocalHost names this machine in a Spawn. An empty host there means the host of the active pane.
const LocalHost = "local"

// RemoteSpawn is a program to start on another host.
type RemoteSpawn struct {
	// Command is the program and its arguments. Empty runs the host's shell.
	Command []string
	// Dir is the working directory on the host. Empty is the host's choice.
	Dir string
	// Env is what the pane sets for the program. It is never the client's environment.
	Env        []string
	Cols, Rows int
}

// Hosts starts programs on other hosts. Spawn and Adopt run under the multiplexer's lock and never block.
type Hosts interface {
	Spawn(host string, spawn RemoteSpawn, sink Sink) (Backend, error)
	// Adopt takes back a program that a server started earlier on a host, by its key.
	Adopt(host, key string, spawn RemoteSpawn, sink Sink) (Backend, error)
}
