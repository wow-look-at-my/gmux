// pane_list.go holds the pane list command.

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wow-look-at-my/go-tmux/server"
)

var paneListFlags struct {
	target string
	json   bool
}

var paneListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "List the panes of every session, or of one",
	Long: "A line is SESSION:WINDOW %PANE, * on the active pane and - on any other, then the program, its directory and its size.\n" +
		"%PANE and SESSION:WINDOW are targets for pane send and pane capture.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		resp, err := server.Ask(socket(), server.Request{Op: server.OpPanes, Target: paneListFlags.target})
		if err != nil {
			return err
		}
		if paneListFlags.json {
			return printJSON(cmd.OutOrStdout(), resp.Panes, []server.PaneLine{})
		}
		for _, p := range resp.Panes {
			fmt.Fprintln(cmd.OutOrStdout(), paneLine(p))
		}
		return nil
	},
}

// paneLine is one pane as a person reads it.
func paneLine(p server.PaneLine) string {
	mark := "-"
	if p.Active {
		mark = "*"
	}
	parts := []string{
		fmt.Sprintf("%s:%d", p.Session, p.Window), fmt.Sprintf("%%%d", p.ID), mark, p.Command, p.Dir,
		fmt.Sprintf("[%dx%d]", p.Cols, p.Rows),
	}
	if p.Title != "" {
		parts = append(parts, fmt.Sprintf("%q", p.Title))
	}
	if p.Host != "" {
		parts = append(parts, "@"+p.Host)
	}
	if p.Floating {
		parts = append(parts, "(floating)")
	}
	if p.Status != "" && p.Status != "idle" {
		parts = append(parts, "("+p.Status+")")
	}
	if p.PR != nil {
		parts = append(parts, pullText(*p.PR))
	}
	if p.Bell {
		parts = append(parts, "(bell)")
	}
	return strings.Join(parts, " ")
}

// pullText is a pull request as a person reads it in a listing: its number, its state, and how its checks and its
// review stand.
func pullText(pr server.PullLine) string {
	text := fmt.Sprintf("#%d %s", pr.Number, pr.State)
	for _, word := range []string{pr.Checks, pr.Review} {
		if word != "" {
			text += " " + word
		}
	}
	return "(" + text + ")"
}

// printJSON writes a value as indented JSON. A list with nothing in it prints as empty, not as null.
func printJSON[T any](out io.Writer, list []T, empty []T) error {
	if list == nil {
		list = empty
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "\t")
	return enc.Encode(list)
}

func init() {
	paneListCmd.Flags().StringVarP(&paneListFlags.target, "target", "t", "", "list the panes of this session only")
	paneListCmd.Flags().BoolVar(&paneListFlags.json, "json", false, "print the panes as JSON")
	paneCmd.AddCommand(paneListCmd)
}
