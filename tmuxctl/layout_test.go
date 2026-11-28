package tmuxctl

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/layout"
)

// These strings are tmux's own, read from window_layout.
var tmuxLayouts = []string{
	"a87d,100x30,0,0,0",
	"af1e,57x13,0,0,1",
	"6b8b,100x30,0,0{50x30,0,0,0,49x30,51,0,1}",
}

func TestLayoutStringsRoundTrip(t *testing.T) {
	for _, s := range tmuxLayouts {
		c, err := ParseLayout(s)
		require.NoError(t, err, s)
		assert.Equal(t, s, FormatLayout(c))
		_, err = layout.Build(c)
		assert.NoError(t, err, s)
	}
}

func TestParseLayoutReadsSplits(t *testing.T) {
	c, err := ParseLayout("6b8b,100x30,0,0{50x30,0,0,0,49x30,51,0,1}")
	require.NoError(t, err)
	assert.Equal(t, layout.Cell{W: 100, H: 30, Dir: layout.Columns, Kids: []layout.Cell{
		{W: 50, H: 30, ID: 0},
		{X: 51, W: 49, H: 30, ID: 1},
	}}, c)
	stacked := FormatLayout(layout.Cell{W: 20, H: 9, Dir: layout.Rows, Kids: []layout.Cell{
		{W: 20, H: 4, ID: 2},
		{Y: 5, W: 20, H: 4, ID: 3},
	}})
	back, err := ParseLayout(stacked)
	require.NoError(t, err)
	assert.Equal(t, layout.Rows, back.Dir)
}

func TestParseLayoutRefusesBadText(t *testing.T) {
	for _, s := range []string{
		"",
		"zzzz,10x10,0,0,1",
		"0000,10x10,0,0,1",
		"a87d,100x30,0,0,0,",
		"a87d",
		FormatLayout(layout.Cell{W: 10, H: 3, ID: 1}) + "x",
	} {
		_, err := ParseLayout(s)
		assert.Error(t, err, s)
	}
	for _, body := range []string{"10x3,0,0", "10x3,0,0<", "10x3,0,0{5x3,0,0,1", "10x,0,0,1", "10x3;0,0,1"} {
		_, err := ParseLayout(fmt.Sprintf("%04x,%s", checksum(body), body))
		assert.Error(t, err, body)
	}
}
