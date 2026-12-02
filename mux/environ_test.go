package mux

import (
	"os"
	"testing"
)

func TestAPanesProgramReadsItsEntryFromTheDirectoryOfTheServer(t *testing.T) {
	m := New(Config{Shell: "/bin/sh", Socket: "/tmp/test.sock", Terminfo: "/the/richer/entry"})
	t.Cleanup(m.Close)

	// A session whose terminal named no directory gets the pane's alone.
	plain := newSession(t, m, SessionOptions{Env: append(without(os.Environ(), "TERMINFO", "TERMINFO_DIRS"), "PS1=$ ", "ENV=")})
	typeLine(m, plain, "echo $TERM :$TERMINFO: :${TERMINFO_DIRS-none}:")
	shows(t, m, plain, "xterm-256color :/the/richer/entry: :none:")

	// The entries a session read before stay in reach after the pane's own, with the host's database last.
	outer := newSession(t, m, SessionOptions{Name: "outer", Env: append(without(os.Environ(), "TERMINFO", "TERMINFO_DIRS"),
		"PS1=$ ", "ENV=", "TERMINFO=/of/the/terminal", "TERMINFO_DIRS=/mine")})
	typeLine(m, outer, "echo :$TERMINFO: :$TERMINFO_DIRS:")
	shows(t, m, outer, ":/the/richer/entry: :/of/the/terminal:/mine:")

	// A gmux in a pane of a gmux names the same directory, and adds nothing.
	inner := newSession(t, m, SessionOptions{Name: "inner", Env: append(without(os.Environ(), "TERMINFO", "TERMINFO_DIRS"),
		"PS1=$ ", "ENV=", "TERMINFO=/the/richer/entry")})
	typeLine(m, inner, "echo :$TERMINFO: :${TERMINFO_DIRS-none}:")
	shows(t, m, inner, ":/the/richer/entry: :none:")
}

func TestAServerWithNoDirectoryLeavesTheSessionsOwn(t *testing.T) {
	m := newMux(t)
	s := newSession(t, m, SessionOptions{Env: append(without(os.Environ(), "TERMINFO"), "PS1=$ ", "ENV=", "TERMINFO=/of/the/user")})
	typeLine(m, s, "echo :$TERMINFO:")
	shows(t, m, s, ":/of/the/user:")
}

// without is an environment with some variables taken out.
func without(env []string, names ...string) []string {
	var out []string
	for _, entry := range env {
		keep := true
		for _, name := range names {
			if len(entry) > len(name) && entry[:len(name)+1] == name+"=" {
				keep = false
			}
		}
		if keep {
			out = append(out, entry)
		}
	}
	return out
}
