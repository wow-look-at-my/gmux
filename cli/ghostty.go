// ghostty.go holds the command group for the Ghostty terminal.

package cli

var ghosttyCmd = group("ghostty", "Work with the Ghostty terminal")

func init() { root.AddCommand(ghosttyCmd) }
