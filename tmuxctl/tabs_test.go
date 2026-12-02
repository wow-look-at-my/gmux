package tmuxctl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTabsReadBackAsTheyWereWritten(t *testing.T) {
	places := []Tabs{
		{Shown: 7, Panes: []int{4, 7, 12}},
		{Shown: 3, Panes: []int{3, 9}},
	}
	text := FormatTabs(places)
	assert.Equal(t, "%7:%4,%7,%12 %3:%3,%9", text)
	got, err := ParseTabs(text)
	require.NoError(t, err)
	assert.Equal(t, places, got)

	none, err := ParseTabs("")
	require.NoError(t, err)
	assert.Empty(t, none, "a window whose panes are each alone in a place writes nothing")

	for _, bad := range []string{"%7", "7:%4,%7", "%7:4", "%7:%4,"} {
		_, err := ParseTabs(bad)
		assert.Error(t, err, bad)
	}
	assert.Equal(t, Cmd{"new-tab", "-t", "%4"}, NewTab("%4"))
	assert.Equal(t, Cmd{"move-tab", "-t", "%7", "%4", "right", "0"}, MoveTab("%4", "%7", "right", 0))
}
