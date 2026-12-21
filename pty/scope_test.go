package pty

import (
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A terminal from a snap leaves the library path of the snap to all it starts, and names a runtime directory of
// its own. A program of the host that speaks to systemd gets neither.
func TestAProgramOfTheHostGetsNoTraceOfTheTerminalThatStartedGmux(t *testing.T) {
	t.Setenv("LD_LIBRARY_PATH", "/snap/term/current/lib")
	t.Setenv("LD_PRELOAD", "/snap/term/current/lib/hook.so")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000/snap.term")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nowhere")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent")

	env := tidy()
	uid := strconv.Itoa(os.Getuid())
	assert.Contains(t, env, "XDG_RUNTIME_DIR=/run/user/"+uid)
	assert.Contains(t, env, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/"+uid+"/bus")
	assert.Contains(t, env, "SSH_AUTH_SOCK=/tmp/agent", "the rest of the environment stays")
	for _, pair := range env {
		assert.NotRegexp(t, "^LD_", pair, "a library path of the terminal")
		assert.NotContains(t, pair, "snap.term")
		assert.NotContains(t, pair, "/nowhere")
	}
}
