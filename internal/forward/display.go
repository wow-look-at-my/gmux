// display.go reads the name of an X display and connects to it.

package forward

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/internal/names"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// xSockets is the directory of the sockets of the local displays. xPort is the port of the first display.
var xSockets = "/tmp/.X11-unix"

const xPort = 6000

// display is where an X server listens.
type display struct {
	// name is the display as the user has it.
	name string
	// path is the socket launchd names. host is empty for a local display.
	path, host string
	number     int
	screen     uint32
}

// readDisplay reads a display in the forms host:n.s, unix:n.s, :n.s and the path of a socket.
func readDisplay(name string) (display, error) {
	d := display{name: name}
	if name == "" {
		return d, fmt.Errorf("DISPLAY is not set")
	}
	for _, r := range name {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789:/.-_", r) {
			return d, fmt.Errorf("DISPLAY %q is invalid: it has the character %q", name, r)
		}
	}
	if _, after, ok := strings.Cut(name, ":"); ok {
		// A screen ssh cannot read is the first one.
		_, screen, _ := strings.Cut(after, ".")
		if n, err := strconv.ParseUint(screen, 10, 32); err == nil && n <= 400 {
			d.screen = uint32(n)
		}
	}
	if d.path = socketOf(name); d.path == "" && name[0] == '/' {
		return d, fmt.Errorf("DISPLAY %q is no socket", name)
	} else if d.path != "" {
		return d, nil
	}
	host, number, ok := cutNumber(name)
	if !ok {
		return d, fmt.Errorf("DISPLAY %q has no display number", name)
	}
	d.host, d.number = host, number
	if d.host != "" && d.number > 0xffff-xPort {
		return d, fmt.Errorf("DISPLAY %q has a number past the last port", name)
	}
	return d, nil
}

// cutNumber takes a display name apart. The host of a local display is empty.
func cutNumber(name string) (host string, number int, ok bool) {
	at := strings.LastIndexByte(name, ':')
	if at < 0 {
		return "", 0, false
	}
	text, _, _ := strings.Cut(name[at+1:], ".")
	parsed, err := strconv.ParseUint(text, 10, 31)
	if err != nil {
		return "", 0, false
	}
	if host = strings.TrimSuffix(name[:at], ":"); host == "unix" {
		host = ""
	}
	return host, int(parsed), true
}

// socketOf is the socket a display names by its path, with or without a screen after it. launchd names one so.
func socketOf(name string) string {
	if !strings.HasPrefix(name, "/") {
		return ""
	}
	for _, path := range []string{name, strings.TrimSuffix(name, filepath.Ext(name))} {
		if info, err := os.Stat(path); err == nil && info.Mode().Type() == os.ModeSocket {
			return path
		}
	}
	return ""
}

// dial connects to the X server.
func (d display) dial(ctx context.Context, conf *sshconf.Config) (net.Conn, error) {
	path := d.path
	if path == "" && d.host == "" {
		path = filepath.Join(xSockets, "X"+strconv.Itoa(d.number))
	}
	if path != "" {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}
	return names.Dial(ctx, socketDialer(conf), conf.Network(), d.host, strconv.Itoa(xPort+d.number))
}
