// pane.go holds the pane command, the group of the commands that act on a pane.

package cli

var paneCmd = group("pane", "List the panes, type into one and read one")

func init() { root.AddCommand(paneCmd) }
