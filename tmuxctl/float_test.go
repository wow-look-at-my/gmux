package tmuxctl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

func TestFloatingPanesReadBackAsTheyWereWritten(t *testing.T) {
	floats := []Float{
		{Pane: 4, Rect: layout.Rect{X: 10, Y: 3, W: 40, H: 12}},
		{Pane: 12, Rect: layout.Rect{W: 4, H: 3}},
	}
	text := FormatFloats(floats)
	assert.Equal(t, "%4:10,3,40,12 %12:0,0,4,3", text)
	got, err := ParseFloats(text)
	require.NoError(t, err)
	assert.Equal(t, floats, got)

	none, err := ParseFloats("")
	require.NoError(t, err)
	assert.Empty(t, none, "a window with no floating pane writes nothing")

	for _, bad := range []string{"%4", "4:1,1,4,4", "%4:1,1", "%4:1,1,0,4"} {
		_, err := ParseFloats(bad)
		assert.Error(t, err, bad)
	}
	assert.Equal(t, Cmd{"move-float", "-t", "%4", "1,2,30,10"}, MoveFloat("%4", layout.Rect{X: 1, Y: 2, W: 30, H: 10}))
}
