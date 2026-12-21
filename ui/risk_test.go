package ui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The group row warns for as long as something can end the server and every session at once. The cell is a black
// mark on yellow. Its tooltip says what the risk is and what ends it, and a click runs that command.
func TestTheGroupRowWarnsWhileSomethingCanEndTheServerWithEverySession(t *testing.T) {
	r := newRig(t, 100, 24)
	_, there := r.client.View().UI().Target(idRisk)
	assert.False(t, there, "a server with no word about a risk has no warning")

	risk := "systemd-oomd can end the control group /app.slice/term.scope whole, and gmux with it"
	r.client.risk = func() string { return risk }
	r.client.shield = func() []string { return []string{"/bin/sh", "-c", "echo shield-ran; exec cat"} }
	assert.Contains(t, r.groupRow(), "⚠")
	tip, _ := r.tooltip(idRisk)
	assert.Contains(t, tip, "At risk: "+risk)
	assert.Contains(t, tip, "Run nothing you care about in gmux until `gmux server shield` ran one time")

	x, y := r.at(idRisk)
	mark := r.frame().At(x, y)
	theme := r.client.View().Theme()
	assert.Equal(t, theme["riskText"], mark.Style.Fg, "the mark is black")
	assert.Equal(t, theme["risk"], mark.Style.Bg, "on yellow")
	assert.NotEqual(t, theme["bar"], mark.Style.Bg, "the cell stands out from its bar")

	info, _ := r.mux.Info(r.session)
	before := len(info.Windows)
	r.clickOn(idRisk)
	info, _ = r.mux.Info(r.session)
	require.Len(t, info.Windows, before+1, "a click runs the command in a window of its own")
	r.eventually(func() bool { return strings.Contains(strings.Join(r.window(), "\n"), "shield-ran") },
		"the window never showed the command")
	_, there = r.client.View().UI().Target(idRisk)
	assert.True(t, there, "the warning stays while the risk does")

	risk = ""
	r.frame()
	_, there = r.client.View().UI().Target(idRisk)
	assert.False(t, there, "the warning goes with the risk")
	assert.NotContains(t, r.groupRow(), "⚠")
}
