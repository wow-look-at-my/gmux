// pointer_test.go covers the shape of the mouse pointer over a pane, and the line a pane draws over text.

package ui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/cell"
	"github.com/wow-look-at-my/tml/input"
)

func TestThePointerTakesTheShapeTheProgramUnderItAsksFor(t *testing.T) {
	r := newRig(t, 60, 12)
	var shapes []string
	r.client.setPointer = func(_ *tml.Program, shape string) { shapes = append(shapes, shape) }
	r.typeLine(`printf '\033]22;text\033\\shaped-%s\n' pointer`)
	r.shows("shaped-pointer")
	r.send(frameMsg{})
	assert.Empty(t, shapes, "the pointer is over no pane yet")

	r.mouse(input.Motion, input.ButtonNone, 5, topRows+2)
	assert.Equal(t, []string{"text"}, shapes)
	r.mouse(input.Motion, input.ButtonNone, 6, topRows+2)
	assert.Len(t, shapes, 1, "the terminal hears of a shape one time")

	// Over a bar the pointer is the terminal's own again.
	r.mouse(input.Motion, input.ButtonNone, 5, 0)
	assert.Equal(t, []string{"text", ""}, shapes)

	// A name that is no shape asks for the terminal's own.
	r.mouse(input.Motion, input.ButtonNone, 5, topRows+2)
	require.Equal(t, []string{"text", "", "text"}, shapes)
	r.typeLine(`printf '\033]22;no shape!\033\\cleared-%s\n' pointer`)
	r.shows("cleared-pointer")
	r.send(frameMsg{})
	assert.Equal(t, []string{"text", "", "text", ""}, shapes)
}

func TestAPaneDrawsALineOverText(t *testing.T) {
	r := newRig(t, 60, 12)
	r.typeLine(`printf '\033[53mover\033[55m-%s\n' plain`)
	r.shows("over-plain")
	frame := r.frame()
	for y := topRows; y < r.height-bottomRows; y++ {
		var row strings.Builder
		for x := range r.width {
			row.WriteString(frame.At(x, y).Text)
		}
		// The text the program printed follows the prompt. The line that typed it holds other text.
		x := strings.Index(row.String(), "over-plain")
		if x < 0 {
			continue
		}
		assert.True(t, frame.At(x, y).Style.Has(cell.Overline), "the text under the line")
		assert.False(t, frame.At(x+5, y).Style.Has(cell.Overline), "the text after it")
		return
	}
	t.Fatalf("no row starts with the text:\n%s", strings.Join(r.window(), "\n"))
}
