// float.go holds the floating panes of a gmux host's control mode. tmux has none, so only a gmux gets these.

package tmuxctl

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/layout"
)

<<<<<<< HEAD
// FloatsVar is the format variable a gmux host expands to the floating panes
// of a window.
const (
	FloatsVar = "gmux_floats"
	GutterVar = "gmux_gutter"
)
=======
// FloatsVar is the format variable a gmux host expands to the floating panes of a window.
const FloatsVar = "gmux_floats"
>>>>>>> origin/master

// Float is a floating pane: its number and the cells it takes, frame included.
type Float struct {
	Pane int
	Rect layout.Rect
}

// FormatRect writes a rect as X,Y,W,H.
func FormatRect(r layout.Rect) string {
	return strconv.Itoa(r.X) + "," + strconv.Itoa(r.Y) + "," + strconv.Itoa(r.W) + "," + strconv.Itoa(r.H)
}

// ParseRect reads a rect FormatRect wrote.
func ParseRect(s string) (layout.Rect, error) {
	var r layout.Rect
	if _, err := fmt.Sscanf(s, "%d,%d,%d,%d", &r.X, &r.Y, &r.W, &r.H); err != nil {
		return layout.Rect{}, fmt.Errorf("not a rect: %q", s)
	}
	if r.W <= 0 || r.H <= 0 {
		return layout.Rect{}, fmt.Errorf("a rect with no cells: %q", s)
	}
	return r, nil
}

// FormatFloats writes the floating panes of a window, the front one last: %N:X,Y,W,H for each, with spaces between.
func FormatFloats(floats []Float) string {
	parts := make([]string, len(floats))
	for i, f := range floats {
		parts[i] = "%" + strconv.Itoa(f.Pane) + ":" + FormatRect(f.Rect)
	}
	return strings.Join(parts, " ")
}

// ParseFloats reads what FormatFloats wrote.
func ParseFloats(s string) ([]Float, error) {
	var floats []Float
	for _, part := range strings.Fields(s) {
		pane, rect, ok := strings.Cut(part, ":")
		if !ok {
			return nil, fmt.Errorf("not a floating pane: %q", part)
		}
		n, ok := PaneID(pane)
		if !ok {
			return nil, fmt.Errorf("not a pane: %q", pane)
		}
		r, err := ParseRect(rect)
		if err != nil {
			return nil, err
		}
		floats = append(floats, Float{Pane: n, Rect: r})
	}
	return floats, nil
}

// NewFloat starts a program in a new floating pane of a window.
func NewFloat(window string) Cmd { return Cmd{"new-float", "-t", window} }

// ToggleFloat floats a pane, or tiles a floating one.
func ToggleFloat(pane string) Cmd { return Cmd{"toggle-float", "-t", pane} }

// MoveFloat puts a floating pane at cells of its window, frame included.
func MoveFloat(pane string, r layout.Rect) Cmd { return Cmd{"move-float", "-t", pane, FormatRect(r)} }
