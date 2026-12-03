package ui

import (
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
	r.eventually(func() bool {
		// The link of the temporary directory can have another name.
		got, _ := filepath.EvalSymlinks(r.mux.ActivePane(r.session).Info().Dir)
		want, _ := filepath.EvalSymlinks(where)
		return got == want
	}, "the pane never said where it is")

	r.keys(prefixKey, "s")
	r.pick("New session")
	made := r.client.Session()
	require.NotSame(t, r.session, made)

	// Its shell has the environment of that session, and starts where that pane is.
	r.mux.ActivePane(made).Type([]byte("echo home=${HOME:-none} ps1=\"$PS1\" in=$(pwd -P)\n"))
	want, _ := filepath.EvalSymlinks(where)
	r.shows("in=" + want)
	screen := strings.Join(r.window(), "\n")
	assert.NotContains(t, screen, "home=none", "the shell has the user's home")
	assert.Contains(t, screen, "ps1=$ ", "and the rest of the session's environment")
	info, _ := r.mux.Info(made)
	assert.Equal(t, filepath.Base(where), info.Name, "the session takes the name of its directory")
}
