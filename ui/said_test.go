package ui

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTheLastThingSaidStaysOnTheBarAndAClickListsTheLog(t *testing.T) {
	r := newRig(t, 120, 16)
	for _, text := range []string{"copied 4 chars", "forgot the host web", "copied the last output"} {
		r.client.say(r.program, text)
		r.now = r.now.Add(time.Second)
	}
	_, info := r.bars()
	assert.Contains(t, info, "copied the last output")

	// The line stays after its time, in the look of an old one.
	r.now = r.now.Add(time.Hour)
	_, info = r.bars()
	assert.Contains(t, info, "copied the last output")
	assert.Contains(t, r.client.Props()["noteLook"].String(), "chip.note.old")

	r.clickOn("log")
	require.Equal(t, "menu", r.client.overlay())
	labels := r.menuLabels()
	require.Len(t, labels, 3)
	assert.Contains(t, labels[0], "copied the last output", "the newest line is first")
	assert.Contains(t, labels[2], "copied 4 chars")

	// A key that types filters the list, also a key the menu moves with, and backspace takes it back.
	for _, k := range "hOst" {
		r.keys(string(k))
	}
	labels = r.menuLabels()
	require.Len(t, labels, 1)
	assert.Contains(t, labels[0], "forgot the host web")
	r.keys("x")
	assert.Equal(t, []string{"no line holds that"}, r.menuLabels())
	for range 5 {
		r.keys("backspace")
	}
	assert.Len(t, r.menuLabels(), 3)

	// A line that is picked is copied.
	r.keys("down", "enter")
	assert.Equal(t, "copied the last output", r.client.clip)
	assert.Equal(t, "", r.client.overlay())
}

func TestTheLogKeepsItsNewestLines(t *testing.T) {
	r := newRig(t, 80, 12)
	for range logMax + 5 {
		r.client.say(r.program, "line")
	}
	assert.Len(t, r.client.log, logMax)
}
