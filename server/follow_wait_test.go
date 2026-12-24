package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/wow-look-at-my/go-containers/set"
)

func TestAHostWithNoLinkIsLeftAloneAfterALookWithNoAnswer(t *testing.T) {
	f := &following{busy: set.New[string](), wait: map[string]int{}}
	looks := func(intervals int, up, answers bool) int {
		n := 0
		for range intervals {
			if f.begin("box", up) {
				n++
				assert.False(t, f.begin("box", up), "a second look started beside the first")
				f.end("box", answers)
			}
		}
		return n
	}
	assert.Equal(t, 5, looks(5, false, true), "a host that answers is looked at in each interval")
	assert.Equal(t, 3, looks(3*missedLooks, false, false), "each look at a host that refuses starts an ssh")
	assert.Equal(t, 4, looks(4, true, false), "a look over a link starts none, so it runs in each interval")
}
