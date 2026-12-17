package cli

import (
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
)

// shellOnly marks a command that has no place in a menu.
const shellOnly = ""

// menuFor says where the menus do what each command does. A user of the screen alone must reach all of it, so a
// new command gets its menu item first and its line here second.
var menuFor = map[string]string{
	"host add":        "Hosts › Add a host…",
	"host connect":    "Hosts › a host › Connect again",
	"host disconnect": "Hosts › a host › Disconnect",
	"host list":       "Hosts",
	"host mirror":     "Hosts › Connect to a host…, and Hosts › a host › Show everything on",
	"host remove":     "Hosts › a host › Forget",
	"pane float":      "Pane › Float a new pane",
	"pane move":       "Pane › Move to",
	"pane share":      "Pane › Also show in",
	"pane state":      "Stopped panes › This pane › Add it to the list, and Done: take it off the list",
	"server kill":     "Stop gmux",
	"session attach":  "Session, and Sessions on… for a session of a host",
	"session kill":    "Session › End this session, and Disconnect for a session of a host",
	"session list":    "Session, with the sessions of each host that is up",
	"session mirror":  "Session › a session @host, and Hosts › a host › Sessions on…",
	"session new":     "Session › New session, and New session on host",
	"session rename":  "Session › Rename this session…",

	// A script types into a pane and reads one. A person does both on the screen.
	"pane send":    shellOnly,
	"pane capture": shellOnly,
	// A script lists the panes, and waits for a bell or for a program that waits. The bars show both to a person.
	"pane list": shellOnly,
	"pane wait": shellOnly,
	// A server runs before any screen shows.
	"server start":   shellOnly,
	"server run":     shellOnly,
	"server control": shellOnly,
	// An upgrade starts from the shell that installed the new gmux, and an attach from it does the same.
	"server upgrade": shellOnly,
	// Root sets the score of the server, and sudo asks for a password in the shell that ran it.
	"server shield": shellOnly,
	// These write to the shell that ran them.
	"ghostty config": shellOnly,
	"version":        shellOnly,
}

func TestEveryCommandSaysWhereTheMenusDoTheSame(t *testing.T) {
	var commands []string
	var walk func(cmd *cobra.Command, path string)
	walk = func(cmd *cobra.Command, path string) {
		kids := cmd.Commands()
		if len(kids) == 0 {
			commands = append(commands, path)
			return
		}
		for _, kid := range kids {
			if kid.Name() == "help" || kid.Name() == "completion" {
				continue
			}
			walk(kid, strings.TrimSpace(path+" "+kid.Name()))
		}
	}
	walk(root, "")

	listed := make([]string, 0, len(menuFor))
	for path := range menuFor {
		listed = append(listed, path)
	}
	sort.Strings(commands)
	sort.Strings(listed)
	assert.Equal(t, commands, listed, "each command has a line in menuFor, and menuFor names no command that is gone")
}
