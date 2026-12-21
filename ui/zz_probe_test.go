package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-tmux/mux"
	"testing"
)

func TestZZProbe(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 12, mux.Config{Hosts: fake}, fake)
	made, err := fake.MirrorAll(r.mux, "web")
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "BEFORE %q\n", r.groupRow())
	for _, c := range r.cells() {
		fmt.Fprintf(&out, "cell %s %s\n", c.id, c.look)
	}
	r.clickOn(groupPrefix + strconv.Itoa(made[0].ID))
	f := r.frame()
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
