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
	"host add":        "Hosts… › Add a host…",
	"host connect":    "Hosts… › a host › Connect again",
	"host disconnect": "Hosts… › a host › Disconnect",
	"host list":       "Hosts…",
	"host remove":     "Hosts… › a host › Forget",
	"pane float":      "Float a new pane",
	"pane move":       "Move to…",
	"pane share":      "Show it elsewhere…",
	"server kill":     "Stop gmux…",
	"session attach":  "Sessions…, and tmux sessions on… for a session of a host",
	"session kill":    "Sessions… › End this session…",
	"session list":    "Sessions…, and tmux sessions on… for those of a host",
	"session mirror":  "Hosts… › a host › tmux sessions on…",
	"session new":     "New session, and New session on…",
	"session rename":  "Sessions… › Rename…",

	// A script types into a pane and reads one. A person does both on the screen.
	"pane send":    shellOnly,
	"pane capture": shellOnly,
	// A server runs before any screen shows.
	"server start":   shellOnly,
	"server run":     shellOnly,
	"server control": shellOnly,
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
