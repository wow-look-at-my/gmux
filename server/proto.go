// proto.go holds what a client and the server say to each other: one JSON value per line, over a unix socket.

package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// The operations a client asks for.
const (
	OpAttach      = "attach"
	OpNew         = "new"
	OpList        = "list"
	OpKillServer  = "kill-server"
	OpKillSession = "kill-session"
	OpSendKeys    = "send-keys"
	OpCapture     = "capture"
	OpRename      = "rename"
	// OpPanes lists every pane, or the panes of the session Target names.
	OpPanes = "panes"
	// OpWait answers when a program rings the bell, asks for a notification or comes to wait for its user.
	OpWait = "wait"
	// OpFloat starts Command in a new floating pane of the session Target names, on Host.
	OpFloat = "float"
	// OpMove moves the pane in focus of the session Target names to window. Window of the session To names.
	OpMove = "move"
	// OpShare shows the pane in focus of the session Target names in window Window of the session To names too.
	OpShare = "share"
	// OpHosts lists the hosts, OpConnect reaches the host Target names, and OpDisconnect leaves it whole.
	OpHosts      = "hosts"
	OpConnect    = "connect"
	OpDisconnect = "disconnect"
	// OpRemoteSessions lists the sessions on Host, and OpMirror shows the Target names in a new session.
	OpRemoteSessions = "remote-sessions"
	OpMirror         = "mirror"
	// OpVersion answers with the release the server was built as.
	OpVersion = "version"
	OpUpgrade = "upgrade"
	// OpShield answers with the process id of the server, and the score the out-of-memory killer counts it at.
	OpShield = "shield"
	// OpMirrorAll shows every session of Host that no session shows yet. Output names the new sessions.
	OpMirrorAll = "mirror-all"
	// OpControl turns the connection into a control-mode session: a gmux on another host keeps its programs here.
	OpControl = "control"
	// OpPaneState says what the program of a pane does when Status is set, and answers with the pane's status.
	OpPaneState = "pane-state"
	// OpResize follows an attach, on the same connection: the client's terminal changed size.
	OpResize = "resize"
)

// Request is one thing a client asks the server to do.
type Request struct {
	Op string `json:"op"`
	// Target names a session. Empty is the one used most recently.
	Target string `json:"target,omitempty"`
	// Create makes an attach start a new session instead of joining one.
	Create bool `json:"create,omitempty"`
	// Name is a new session's name, or the new name of a renamed one.
	Name    string   `json:"name,omitempty"`
	Command []string `json:"command,omitempty"`
	Dir     string   `json:"dir,omitempty"`
	// Host is where a new session's first program runs. Empty is this machine.
	Host string `json:"host,omitempty"`
	// Env is the client's environment, which a new session's programs start with.
	Env  []string `json:"env,omitempty"`
	Cols int      `json:"cols,omitempty"`
	Rows int      `json:"rows,omitempty"`
	// Keys are the keys to send: key names, or text when Literal is set.
	Keys    []string `json:"keys,omitempty"`
	Literal bool     `json:"literal,omitempty"`
	// Light says the client's terminal has a light background.
	Light bool `json:"light,omitempty"`
	// FixedTheme keeps the bars as Light says, whatever colour scheme the terminal reports.
	FixedTheme bool `json:"fixedTheme,omitempty"`
	// Keep makes a kill of the server leave the programs on other hosts running, for the next server to take back.
	Keep bool `json:"keep,omitempty"`
	// To and Window are where a moved pane goes. An empty To is the session the pane is in.
	To     string `json:"to,omitempty"`
	Window int    `json:"window,omitempty"`
	// All makes a listing add the sessions of every host that is up.
	All bool `json:"all,omitempty"`
	// History is the lines of history a capture adds before the screen. A negative count is all of it.
	History int `json:"history,omitempty"`
	// Targets are the sessions a wait listens to. None is every session. Timeout bounds the wait, in milliseconds.
	Targets []string `json:"targets,omitempty"`
	Timeout int      `json:"timeout,omitempty"`
	// Exe is the gmux an upgrade runs in place of the server.
	Exe string `json:"exe,omitempty"`
	// Status is what the program of a pane does. Hold, Stamp and Note are the rest of a mux.Report.
	Status string `json:"status,omitempty"`
	Hold   bool   `json:"hold,omitempty"`
	Stamp  int64  `json:"stamp,omitempty"`
	Note   string `json:"note,omitempty"`
}

// SessionLine is one session in a listing.
type SessionLine struct {
	Name     string `json:"name"`
	Windows  int    `json:"windows"`
	Attached int    `json:"attached"`
	Created  int64  `json:"created"`
	Cols     int    `json:"cols"`
	Rows     int    `json:"rows"`
	// Host is the host of a mirror, or of a session no mirror here shows. It is empty for this machine.
	Host string `json:"host,omitempty"`
	// Remote is set on a session of a host that no mirror here shows.
	Remote bool `json:"remote,omitempty"`
	// Kept is set on a session that holds a program a gmux on another host keeps here.
	Kept bool `json:"kept,omitempty"`
}

// Response is the server's answer.
type Response struct {
	// Error is why the request failed. Empty means it did not.
	Error string `json:"error,omitempty"`
	// Output is text for the client to print.
	Output string `json:"output,omitempty"`
	// Session is the name of the session the request acted on.
	Session  string        `json:"session,omitempty"`
	Sessions []SessionLine `json:"sessions,omitempty"`
	Panes    []PaneLine    `json:"panes,omitempty"`
	// Server names the process of the server that made a listing of sessions.
	Server string `json:"server,omitempty"`
	// Event is what ended a wait: bell, notify, waiting or asking. Pane is the id of its pane.
	Event string `json:"event,omitempty"`
	Pane  int    `json:"pane,omitempty"`
	// Exit says why an attach ended: detached, exited, or closed.
	Exit string `json:"exit,omitempty"`
}

// The reasons an attach ends.
const (
	ExitDetached = "detached"
	ExitExited   = "exited"
	ExitClosed   = "closed"
	// ExitRestart is a server that replaces itself with another gmux. The client attaches to its session again.
	ExitRestart = "restart"
)

// SocketEnv names the variable that overrides the socket path.
const SocketEnv = "GMUX_SOCKET"

// runtimeDirBase is the parent of the per-user runtime directory on systemd hosts. Tests replace it.
var runtimeDirBase = "/run/user"

// SocketPath is where the server with a name listens. An explicit path wins, then the environment, then a
// directory that only this user can read.
func SocketPath(explicit, name string) string {
	if explicit != "" {
		return explicit
	}
	if path := os.Getenv(SocketEnv); path != "" && name == "" {
		return path
	}
	if name == "" {
		name = "default"
	}
	uid := strconv.Itoa(os.Getuid())
	dir := filepath.Join(os.TempDir(), "gmux-"+uid)
	if run := os.Getenv("XDG_RUNTIME_DIR"); run != "" {
		dir = filepath.Join(run, "gmux")
	} else if runtimeDir := filepath.Join(runtimeDirBase, uid); isOwnedDir(runtimeDir) {
		// Non-interactive ssh sessions often lack XDG_RUNTIME_DIR even though systemd keeps /run/user/$UID.
		dir = filepath.Join(runtimeDir, "gmux")
	}
	return filepath.Join(dir, name+".sock")
}

// isOwnedDir reports whether path is an existing directory owned by this user.
func isOwnedDir(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

// WriteMessage sends one value as a line, with open files riding along when there are any.
func WriteMessage(conn *net.UnixConn, value any, files ...*os.File) error {
	line, err := json.Marshal(value)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	var rights []byte
	if len(files) > 0 {
		fds := make([]int, len(files))
		for i, file := range files {
			fds[i] = int(file.Fd())
		}
		rights = syscall.UnixRights(fds...)
	}
	// A socket takes as much of a message as its buffer has room for.
	sent, _, err := conn.WriteMsgUnix(line, rights, nil)
	if err != nil {
		return err
	}
	if sent < len(line) {
		_, err = conn.Write(line[sent:])
	}
	return err
}

// maxLine bounds one message. A request carries an environment, so it is not small.
const maxLine = 1 << 20

// Reader reads the lines of one connection, and the files that ride along with them.
type Reader struct {
	conn  *net.UnixConn
	buf   []byte
	files []*os.File
}

// NewReader reads messages from a connection.
func NewReader(conn *net.UnixConn) *Reader { return &Reader{conn: conn} }

// Read decodes the next line into value.
func (r *Reader) Read(value any) error {
	for {
		for i, b := range r.buf {
			if b == '\n' {
				line := r.buf[:i]
				err := json.Unmarshal(line, value)
				r.buf = append(r.buf[:0], r.buf[i+1:]...)
				return err
			}
		}
		if len(r.buf) > maxLine {
			return errors.New("the message is too long")
		}
		chunk := make([]byte, 64<<10)
		oob := make([]byte, syscall.CmsgSpace(4*8))
		n, oobn, _, _, err := r.conn.ReadMsgUnix(chunk, oob)
		if oobn > 0 {
			r.takeFiles(oob[:oobn])
		}
		if n > 0 {
			r.buf = append(r.buf, chunk[:n]...)
			continue
		}
		if err != nil {
			return err
		}
	}
}

// takeFiles keeps the files a message carried.
func (r *Reader) takeFiles(oob []byte) {
	messages, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return
	}
	for _, message := range messages {
		fds, err := syscall.ParseUnixRights(&message)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			syscall.CloseOnExec(fd)
			r.files = append(r.files, os.NewFile(uintptr(fd), "client"))
		}
	}
}

// Rest is everything the connection sends after the messages read so far, as plain bytes.
func (r *Reader) Rest() io.Reader {
	rest := append([]byte(nil), r.buf...)
	r.buf = nil
	return io.MultiReader(bytes.NewReader(rest), r.conn)
}

// Files hands over the files received so far.
func (r *Reader) Files() []*os.File {
	files := r.files
	r.files = nil
	return files
}

// ErrNoServer is the error of a dial that found no server.
var ErrNoServer = errors.New("no server is running")

// Dial connects to the server at a socket path.
func Dial(path string) (*net.UnixConn, error) {
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("%w on %s: %w", ErrNoServer, path, err)
	}
	return conn, nil
}

// ErrDropped is the error of a request whose connection the server closed with no answer.
var ErrDropped = errors.New("the server closed the connection")

// Ask sends one request and reads its answer. A failure the server reports comes back as an error.
func Ask(path string, req Request) (Response, error) {
	conn, err := Dial(path)
	if err != nil {
		return Response{}, err
	}
	defer conn.Close()
	if err := WriteMessage(conn, req); err != nil {
		return Response{}, err
	}
	var resp Response
	if err := NewReader(conn).Read(&resp); err != nil {
		return Response{}, fmt.Errorf("%w: %w", ErrDropped, err)
	}
	if resp.Error != "" {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}
