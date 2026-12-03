package ui

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/tml/input"
)

// float is the rect of the one floating pane of the rig's window, in the rows of the window area.
func (r *rig) float() layout.Rect {
	r.t.Helper()
	floats := r.mux.View(r.session).Floats
	require.Len(r.t, floats, 1)
	return floats[0].Rect
}

// glyph is the text of a cell of the window area.
func (r *rig) glyph(x, y int) string {
	r.t.Helper()
	return string([]rune(r.window()[y])[x])
}

func TestAFloatingPaneIsDrawnOverTheWindowAndTheMouseMovesIt(t *testing.T) {
	r := newRig(t, 60, 21)
	tiled := r.mux.ActivePane(r.session)
	r.keys("ctrl+b", "f")
	rect := r.float()
	assert.Equal(t, layout.Rect{X: 10, Y: 3, W: 40, H: 12}, rect)
	r.typeLine("echo float-$((40+2))")
	r.shows("float-42")
	assert.Equal(t, "╭", r.glyph(rect.X, rect.Y))
	assert.Equal(t, "╯", r.glyph(rect.X+rect.W-1, rect.Y+rect.H-1))
	assert.Contains(t, r.window()[rect.Y], "╭─ sh ─", "the top edge names the program")

	// The pointer takes the top edge and moves the pane.
	r.mouse(input.Press, input.ButtonLeft, rect.X+5, rect.Y+topRows)
	r.mouse(input.Motion, input.ButtonLeft, rect.X+1, rect.Y+2+topRows)
	r.mouse(input.Release, input.ButtonLeft, rect.X+1, rect.Y+2+topRows)
	moved := r.float()
	assert.Equal(t, layout.Rect{X: rect.X - 4, Y: rect.Y + 2, W: rect.W, H: rect.H}, moved)
	assert.Equal(t, "╭", r.glyph(moved.X, moved.Y))

	// The bottom right corner sizes it.
	corner := layout.Rect{X: moved.X + moved.W - 1, Y: moved.Y + moved.H - 1}
	r.mouse(input.Press, input.ButtonLeft, corner.X, corner.Y+topRows)
	r.mouse(input.Motion, input.ButtonLeft, corner.X+3, corner.Y-1+topRows)
	r.mouse(input.Release, input.ButtonLeft, corner.X+3, corner.Y-1+topRows)
	sized := r.float()
	assert.Equal(t, layout.Rect{X: moved.X, Y: moved.Y, W: moved.W + 3, H: moved.H - 1}, sized)
	float := r.mux.ActivePane(r.session)
	assert.Equal(t, sized.W-2, float.Info().Cols)
	assert.Equal(t, sized.H-2, float.Info().Rows)

	// A click beside it gives the tiled pane the focus, and a click on its frame takes the focus back.
	r.click(input.ButtonLeft, 1, 1+topRows)
	assert.Same(t, tiled, r.mux.ActivePane(r.session))
	r.click(input.ButtonLeft, sized.X, sized.Y+3+topRows)
	assert.Same(t, float, r.mux.ActivePane(r.session))
	assert.Equal(t, sized, r.float(), "a click that does not move leaves the pane where it is")

	// Its menu puts it back among the tiled panes, and the keys float it again.
	r.click(input.ButtonRight, sized.X, sized.Y+3+topRows)
	labels := r.menuLabels()
	require.Contains(t, labels, "Tile this pane")
	require.Contains(t, labels, "Float a new pane")
	r.clickItem(indexOf(labels, "Tile this pane"))
	view := r.mux.View(r.session)
	assert.Empty(t, view.Floats)
	assert.Len(t, view.Panes, 2)
	r.keys("ctrl+b", "F")
	assert.Len(t, r.mux.View(r.session).Floats, 1)
}
