package ui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// The gmux of a host a session is on can be at risk while the server of this machine is safe. The group row then
// warns of that host by name. A click runs the command of that host on it, in a session of its own.
func TestTheGroupRowWarnsOfAHostWhoseGmuxSomethingCanEnd(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 24, mux.Config{Hosts: fake}, fake)
	_, there := r.client.View().UI().Target(idRisk)
	assert.False(t, there, "no host says it is at risk")

	line := "set -- '/usr/bin/gmux' '/run/user/1000/gmux/default.sock'; \"$1\" -S \"$2\" server shield"
	fake.mu.Lock()
	fake.risks = []hosts.Risk{{Host: "web", Risk: "systemd-oomd can end the control group /a.scope whole, and gmux with it", Shield: line}}
	fake.mu.Unlock()
	assert.Contains(t, r.groupRow(), "⚠ web", "the cell names the host")
	tip, _ := r.tooltip(idRisk)
	assert.Contains(t, tip, "At risk on web: systemd-oomd can end the control group /a.scope whole")
	assert.Contains(t, tip, "Run nothing you care about on web until `gmux server shield` ran one time there")

	was := r.session
	r.clickOn(idRisk)
	assert.NotSame(t, was, r.client.session, "the command has a session of its own, which the client shows")
	fake.mu.Lock()
	spawned, commands := fake.spawned, fake.commands
	fake.mu.Unlock()
	require.Len(t, spawned, 1)
	assert.Equal(t, "web", spawned[0], "the command runs on the host that is at risk")
	assert.Equal(t, []string{"/bin/sh", "-c", line}, commands[0], "it is the line the gmux of that host gave")

	// The risk of this machine comes first: its cell is the one a click on runs here.
	r.client.risk = func() string { return "systemd ends gmux when you sign out of this machine" }
	tip, _ = r.tooltip(idRisk)
	assert.Contains(t, tip, "At risk: systemd ends gmux when you sign out of this machine")
}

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
