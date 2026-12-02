// tabs.go holds the tabs of a gmux host's control mode: the panes that share a place of a window. tmux has none,
// so only a gmux gets these.

package tmuxctl

import (
	"fmt"
	"strconv"
	"strings"
)

// TabsVar is the format variable a gmux host expands to the places of a
// window that hold several panes.
const (
	TabsVar    = "gmux_tabs"
	TabRowsVar = "gmux_tabrows"
)

// Tabs is the panes of one place, by number, in tab order, and the one the place shows.
type Tabs struct {
	Shown int
	Panes []int
}

// FormatTabs writes the places of a window that hold several panes: %SHOWN:%A,%B for each, with spaces between.
func FormatTabs(places []Tabs) string {
	parts := make([]string, len(places))
	for i, place := range places {
		panes := make([]string, len(place.Panes))
		for j, n := range place.Panes {
			panes[j] = "%" + strconv.Itoa(n)
		}
		parts[i] = "%" + strconv.Itoa(place.Shown) + ":" + strings.Join(panes, ",")
	}
	return strings.Join(parts, " ")
}

// ParseTabs reads what FormatTabs wrote.
func ParseTabs(s string) ([]Tabs, error) {
	var places []Tabs
	for _, part := range strings.Fields(s) {
		shown, panes, ok := strings.Cut(part, ":")
		if !ok {
			return nil, fmt.Errorf("not the tabs of a place: %q", part)
		}
		place := Tabs{}
		if place.Shown, ok = PaneID(shown); !ok {
			return nil, fmt.Errorf("not a pane: %q", shown)
		}
		for _, pane := range strings.Split(panes, ",") {
			n, ok := PaneID(pane)
			if !ok {
				return nil, fmt.Errorf("not a pane: %q", pane)
			}
			place.Panes = append(place.Panes, n)
		}
		places = append(places, place)
	}
	return places, nil
}

// TabPlaces are the names of the places a moved tab goes to, counted from its target.
var TabPlaces = []string{"tab", "left", "right", "up", "down"}

// NewTab starts a program behind a new tab of a pane's place.
func NewTab(pane string) Cmd { return Cmd{"new-tab", "-t", pane} }

// MoveTab moves a pane to the place of a target pane, or to a side of it. The index is where it goes among the
// target's tabs.
func MoveTab(pane, target, place string, index int) Cmd {
	return Cmd{"move-tab", "-t", target, pane, place, strconv.Itoa(index)}
}
