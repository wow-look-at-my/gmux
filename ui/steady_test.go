package ui

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/tml"
)

// drawFace draws one frame with one cell, and gives the label it shows.
func drawFace(c *Client, label string) string {
	defer c.steadyFrame()
	return c.steady("cell", face{label: label}).label
}

func TestATabKeepsItsFaceUntilAChangeStands(t *testing.T) {
	c := &Client{settle: 50 * time.Millisecond}
	woken := make(chan struct{}, 8)
	c.wake = func() { woken <- struct{}{} }
	assert.Equal(t, "sh", drawFace(c, "sh"), "a new cell shows at once")

	c.settle = time.Hour
	assert.Equal(t, "sh", drawFace(c, "ls"))
	assert.Equal(t, "sh", drawFace(c, "sh"), "a name that comes and goes is never drawn")

	c.settle = 50 * time.Millisecond
	drawFace(c, "vim")
	select {
	case <-woken:
	case <-time.After(wait):
		t.Fatal("nothing asked for the frame that shows the change")
	}
	assert.Equal(t, "vim", drawFace(c, "vim"))
}

func TestAFaceThatNeverRestsStillShows(t *testing.T) {
	c := &Client{settle: 20 * time.Millisecond}
	drawFace(c, "first")
	require.Eventually(t, func() bool { return drawFace(c, time.Now().String()) != "first" }, wait, time.Millisecond)
}

func TestTheUsersOwnInputShowsAtOnce(t *testing.T) {
	r := newRig(t, 60, 12)
	r.client.settle = time.Hour
	r.frame()
	r.mux.RenameWindow(r.session, 0, "renamed")
	windows, _ := r.bars()
	assert.NotContains(t, windows, "renamed", "a change from elsewhere waits")
	r.send(tml.Key{})
	windows, _ = r.bars()
	assert.Contains(t, windows, "renamed")
}

func TestABurstOfChangesAsksForOneFrame(t *testing.T) {
	r := newRig(t, 60, 12)
	r.client.settle = 20 * time.Millisecond
	changing := func() bool {
		r.client.paceMu.Lock()
		defer r.client.paceMu.Unlock()
		return r.client.changing
	}
	r.client.changed(r.program)
	r.client.changed(r.program)
	r.eventually(func() bool { return !changing() }, "the frame never went out")
}
