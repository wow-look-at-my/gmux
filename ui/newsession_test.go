package ui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestANewSessionFromTheMenuStartsLikeTheSessionOnScreen(t *testing.T) {
	r := newRig(t, 100, 24)
	// The session on screen has a home, and its pane is in a directory of its own.
	where := t.TempDir()
	// The line the shell echoes must not hold the text the test waits for.
	r.typeLine("cd " + where + " && echo moved-$((40+2))")
	r.shows("moved-42")

	r.keys(prefixKey, "s")
	r.pick("New session")
	made := r.client.Session()
	require.NotSame(t, r.session, made)

	// Its shell has the environment of that session, and starts where that pane is.
	want, _ := filepath.EvalSymlinks(where)
	r.mux.ActivePane(made).Type([]byte("test \"$HOME\" = '" + os.Getenv("HOME") + "'; echo home-differs=$?\n"))
	r.shows("home-differs=0")
	r.mux.ActivePane(made).Type([]byte("test \"$(pwd -P)\" = '" + want + "'; echo place-differs=$?\n"))
	r.shows("place-differs=0")
	info, _ := r.mux.Info(made)
	assert.Equal(t, filepath.Base(where), info.Name, "the session takes the name of its directory")
}
