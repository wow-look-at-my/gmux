package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestANewSessionFromTheMenuStartsLikeTheSessionOnScreen(t *testing.T) {
	r := newRig(t, 100, 24)
	// The session on screen has a home, and its pane is in a directory of its own.
	where := t.TempDir()
	r.typeLine("cd " + where + " && echo moved")
	r.shows("moved")

	r.keys(prefixKey, "s")
	r.pick("New session")
	made := r.client.Session()
	require.NotSame(t, r.session, made)

	// Its shell has the environment of that session, and starts where that pane is.
	r.mux.ActivePane(made).Type([]byte("echo home=${HOME:-none} in=$(pwd -P)\n"))
	want, _ := filepath.EvalSymlinks(where)
	r.shows("in=" + want)
	screen := strings.Join(r.window(), "\n")
	assert.Contains(t, screen, "home="+os.Getenv("HOME")+" in=", "the shell has the home of the session on screen")
	info, _ := r.mux.Info(made)
	assert.Equal(t, filepath.Base(where), info.Name, "the session takes the name of its directory")
}
