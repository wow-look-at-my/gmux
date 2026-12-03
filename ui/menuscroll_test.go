package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/tml/input"
)

func TestAMenuWithMoreItemsThanRowsScrolls(t *testing.T) {
	names := make([]string, 60)
	for i := range names {
		names[i] = fmt.Sprintf("host%02d", i)
	}
	fake := &fakeHosts{names: names}
	r := newRigOn(t, 80, 24, mux.Config{Hosts: fake}, fake)
	screen := func() string { return strings.Join(r.lines(), "\n") }

	r.keys(prefixKey, "H")
	require.Len(t, r.menuLabels(), len(names)+2, "every host, the item that connects to one, and the item that adds one")
	target, ok := r.client.View().UI().Target(menuID)
	require.True(t, ok)
	assert.GreaterOrEqual(t, target.Rect.Y, 0)
	assert.LessOrEqual(t, target.Rect.Y+target.Rect.H, r.height, "the menu ends on screen")
	assert.Contains(t, screen(), "host00")
	assert.NotContains(t, screen(), "host59", "the last host is past the last row")
	assert.Contains(t, screen(), "▼", "the border says that items are cut off below")

	// The keys walk the whole list, and the marked item stays in view.
	for range names {
		r.keys("down")
	}
	assert.Equal(t, len(names)-1, r.client.menu.Selected(0))
	assert.Contains(t, screen(), "host59")
	assert.NotContains(t, screen(), "host00")
	assert.Contains(t, screen(), "▲")
	r.keys("down", "down", "down")
	assert.Equal(t, 0, r.client.menu.Selected(0), "the mark goes around to the first item")
	assert.Contains(t, screen(), "host00")

	// The wheel moves the list. The host that comes under the pointer takes the mark, and its submenu opens.
	x, y := target.Rect.X+2, target.Rect.Y+1
	for range 10 {
		r.mouse(input.Wheel, input.WheelDown, x, y)
	}
	assert.Equal(t, 10, r.client.menu.First(0))
	assert.Equal(t, 10, r.client.menu.Selected(0))
	assert.Contains(t, screen(), "host10")
	assert.NotContains(t, screen(), "host09")
	require.Equal(t, 2, r.client.menu.Depth(), "the submenu of the host under the pointer is open")
	assert.Contains(t, r.menuLabels(), "New session on host10")

	// A click on that row keeps the submenu of its host open.
	r.click(input.ButtonLeft, x, y)
	require.NotNil(t, r.client.menu)
	assert.Contains(t, r.menuLabels(), "New session on host10")

	// The wheel stops at both ends.
	r.keys("esc")
	r.keys(prefixKey, "H")
	for range 100 {
		r.mouse(input.Wheel, input.WheelDown, x, y)
	}
	assert.Contains(t, screen(), "Add a host…", "the last item shows")
	assert.NotContains(t, screen(), "▼")
	for range 100 {
		r.mouse(input.Wheel, input.WheelUp, x, y)
	}
	assert.Equal(t, 0, r.client.menu.First(0))
}
