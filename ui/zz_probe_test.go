package ui

import (
	"fmt"
	"strings"
	"testing"
)

func TestZZProbe(t *testing.T) {
	r := newRig(t, 100, 12)
	r.withWindows("logs")
	r.otherSession("other")
	f := r.frame()
	var out strings.Builder
	for y := 0; y < 3; y++ {
		fmt.Fprintf(&out, "row %d: %q\n", y, r.lines()[y])
		for x := 0; x < 24; x++ {
			fmt.Fprintf(&out, "  %d %+v\n", x, f.At(x, y))
		}
	}
	for _, c := range r.cells() {
		fmt.Fprintf(&out, "cell %s %s\n", c.id, c.look)
	}
	t.Fatal(out.String())
}
