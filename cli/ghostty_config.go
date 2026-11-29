// ghostty_config.go holds the command that prints the Ghostty key bindings gmux answers to.

package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/ui"
)

// ghosttyKey maps the names gmux gives a key to the names Ghostty gives it.
func ghosttyKey(key string) string {
	key = strings.ReplaceAll(key, "meta+", "super+")
	if sign, found := strings.CutSuffix(key, "+="); found {
		return sign + "+equal"
	}
	return key
}

var ghosttyConfigCmd = &cobra.Command{
	Use:   "config",
	Short: "Print the key bindings that make Ghostty's own shortcuts act on gmux",
	Long: "Print lines for Ghostty's configuration file. Each makes a super key send the sequence gmux reads as that\n" +
		"key, so the key acts on gmux's windows and panes with no prefix. Outside gmux the keys do nothing useful.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		out := cmd.OutOrStdout()
		fmt.Fprintln(out, "# gmux: the super key acts on gmux's windows and panes. Made by `gmux ghostty config`.")
		for _, key := range ui.DirectKeys() {
			fmt.Fprintf(out, "# %s\nkeybind = %s=csi:%s\n", key.Help, ghosttyKey(key.Key),
				strings.TrimPrefix(key.Sequence, "\x1b["))
		}
		return nil
	},
}

func init() { ghosttyCmd.AddCommand(ghosttyConfigCmd) }
