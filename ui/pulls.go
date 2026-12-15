// pulls.go holds the cell of the information row for the pull request of the branch the pane in focus is on.

package ui

import (
	"strconv"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/prs"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/sema"
)

// pullMarks are how the checks of a pull request stand, as the cell draws it.
var pullMarks = map[string]string{prs.Passed: "✓", prs.Failed: "✗", prs.Running: "…"}

// pullOf is the pull request of the pane in focus. A program on another host has none here: its checkout is not on
// this machine.
func (c *Client) pullOf(p mux.PaneInfo) (prs.PR, bool) {
	if c.prs == nil || p.Host != "" {
		return prs.PR{}, false
	}
	return c.prs.For(p.Dir)
}

// pullLabel is what the cell says: the number, how the checks stand while it is open, and what a review decided.
func pullLabel(pr prs.PR) string {
	label := "#" + strconv.Itoa(pr.Number)
	if pr.State != prs.Open {
		return label + " " + pr.State
	}
	if pr.Draft {
		label += " draft"
	}
	if mark := pullMarks[pr.Checks]; mark != "" {
		label += " " + mark
	}
	if pr.Review == "approved" || pr.Review == "changes" {
		label += " " + pr.Review
	}
	return label
}

// pullLook is the style of the cell: by its checks while it is open, and by its end after that.
func pullLook(pr prs.PR) string {
	switch {
	case pr.State != prs.Open:
		return "chip.pull." + pr.State
	case pr.Checks != "":
		return "chip.pull." + pr.Checks
	}
	return "chip"
}

// pullTip is the cell's tooltip: the title, and the same facts in words.
func pullTip(pr prs.PR) string {
	tip := "Pull request #" + strconv.Itoa(pr.Number) + " of this branch: " + pr.Title + ". "
	switch {
	case pr.State != prs.Open:
		tip += "It is " + pr.State + ". "
	case pr.Checks != "":
		tip += "Its checks " + map[string]string{prs.Passed: "passed", prs.Failed: "failed", prs.Running: "run"}[pr.Checks] + ". "
	default:
		tip += "It has no checks. "
	}
	switch pr.Review {
	case "approved":
		tip += "A review approved it. "
	case "changes":
		tip += "A review asks for changes. "
	case "required":
		tip += "It has no review yet. "
	}
	return tip + "Click to copy its link"
}

// pullProps adds what the cell draws from.
func (c *Client) pullProps(props tml.Props, p mux.PaneInfo) {
	pr, ok := c.pullOf(p)
	if !ok {
		return
	}
	props["pull"] = sema.StringValue(pullLabel(pr))
	props["pullLook"] = sema.StringValue(pullLook(pr))
	props["pullTip"] = sema.StringValue(pullTip(pr))
}

// copyPull copies the link of the pull request of the pane in focus.
func (c *Client) copyPull(p *tml.Program) {
	pane := c.mux.ActivePane(c.session)
	if pane == nil {
		return
	}
	pr, ok := c.pullOf(pane.Info())
	if !ok {
		return
	}
	c.clip = pr.URL
	p.Copy(pr.URL)
	c.say(p, "copied the link of #"+strconv.Itoa(pr.Number))
}
