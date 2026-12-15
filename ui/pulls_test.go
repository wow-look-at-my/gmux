package ui

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/prs"
)

// fakePRs is the pull request of each directory, as a test says it.
type fakePRs map[string]prs.PR

func (f fakePRs) For(dir string) (prs.PR, bool) {
	pr, ok := f[dir]
	return pr, ok
}

func TestTheInformationRowShowsThePullRequestOfThePanesBranch(t *testing.T) {
	r := newRig(t, 120, 12)
	pulls := fakePRs{}
	r.client.prs = pulls
	assert.False(t, r.onScreen("pull"), "a branch with no pull request has no cell")

	dir := r.mux.ActivePane(r.session).Info().Dir
	link := "https://github.com/acme/app/pull/53"
	pulls[dir] = prs.PR{Number: 53, Title: "Add the thing", URL: link, State: prs.Open, Checks: prs.Passed, Review: "approved"}
	assert.Contains(t, r.screen(), "#53 ✓ approved")
	tip, _ := r.tooltip("pull")
	assert.Contains(t, tip, "Pull request #53 of this branch: Add the thing. Its checks passed. A review approved it.")

	r.clickOn("pull")
	assert.Equal(t, link, r.client.clip, "a click copies the link")
	assert.Contains(t, r.screen(), "copied the link of #53")

	// A program on another host is in no checkout of this machine.
	_, ok := r.client.pullOf(mux.PaneInfo{Host: "web", Dir: dir})
	assert.False(t, ok)
	r.client.prs = nil
	assert.False(t, r.onScreen("pull"), "a server that asks GitHub nothing shows no cell")
}

func TestThePullRequestCellSaysHowTheChecksStand(t *testing.T) {
	for _, c := range []struct {
		pr          prs.PR
		label, look string
	}{
		{prs.PR{Number: 1, State: prs.Open}, "#1", "chip"},
		{prs.PR{Number: 2, State: prs.Open, Checks: prs.Failed, Review: "changes"}, "#2 ✗ changes", "chip.pull.failed"},
		{prs.PR{Number: 3, State: prs.Open, Checks: prs.Running, Draft: true, Review: "required"}, "#3 draft …", "chip.pull.running"},
		{prs.PR{Number: 4, State: prs.Open, Checks: prs.Passed}, "#4 ✓", "chip.pull.passed"},
		{prs.PR{Number: 5, State: prs.Merged, Checks: prs.Failed}, "#5 merged", "chip.pull.merged"},
		{prs.PR{Number: 6, State: prs.Closed}, "#6 closed", "chip.pull.closed"},
	} {
		assert.Equal(t, c.label, pullLabel(c.pr))
		assert.Equal(t, c.look, pullLook(c.pr))
		assert.Contains(t, pullTip(c.pr), "Click to copy its link")
	}
}
