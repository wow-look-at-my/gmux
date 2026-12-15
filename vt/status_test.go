package vt

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// said writes one program status command to a screen.
func said(s *Screen, payload string) {
	s.Write([]byte("\x1b]7501;" + payload + "\x1b\\"))
}

func encoded(text string) string { return base64.StdEncoding.EncodeToString([]byte(text)) }

func TestAProgramSaysWhatItDoes(t *testing.T) {
	s := New(20, 2, Options{})
	var heard []Status
	s.OnStatus(func(status Status) { heard = append(heard, status) })

	said(s, "state=working:app=brew:msg="+encoded("Installing updates"))
	assert.Equal(t, Status{State: StatusWorking, App: "brew", Message: "Installing updates"}, s.ProgramStatus())

	// A report takes the place of the record before it, whole.
	said(s, "state=blocked:kind=permission")
	assert.Equal(t, Status{State: StatusBlocked, Kind: "permission"}, s.ProgramStatus())
	said(s, " state = done : msg = "+strings.TrimRight(encoded("Upgraded 12 packages"), "="))
	assert.Equal(t, Status{State: StatusDone, Message: "Upgraded 12 packages"}, s.ProgramStatus(),
		"white space around a key or a value is no part of it, and the padding of a text can be left off")
	s.Write([]byte("\x1b]7501;state=idle\x07"))
	assert.Equal(t, StatusIdle, s.ProgramStatus().State, "a bell ends the command too")
	said(s, "state=idle")
	said(s, "state=clear")
	assert.Equal(t, Status{}, s.ProgramStatus())
	assert.Len(t, heard, 5, "a report that changes nothing is not passed on")
}

func TestAReportThatBreaksTheRulesIsDropped(t *testing.T) {
	s := New(20, 2, Options{})
	said(s, "state=working")
	for name, payload := range map[string]string{
		"no state":                    "app=brew",
		"a state nobody knows":        "state=sleeping",
		"an id with an empty part":    "state=done:id=a//b",
		"an id with a character":      "state=done:id=a b",
		"a text that is no base64":    "state=done:msg=A",
		"a text with a control":       "state=done:msg=" + encoded("two\nlines"),
		"a title with a control":      "state=done:title=" + encoded("a\x1bb"),
		"a text that is too long":     "state=done:msg=" + encoded(strings.Repeat("x", maxStatusMsg+1)),
		"a command that is too long":  "state=done:app=" + strings.Repeat("x", maxStatusSeq),
		"an id that is too deep":      "state=done:id=" + strings.Repeat("a/", maxStatusDeep) + "a",
		"an id with a part too long":  "state=done:id=" + strings.Repeat("a", maxStatusPart+1),
		"an id that is too long":      "state=done:id=" + strings.Repeat(strings.Repeat("a", 30)+"/", 5),
		"an empty id":                 "state=done:id=",
		"a state in capital letters":  "state=DONE",
		"a state behind a broken key": "State=done",
	} {
		said(s, payload)
		assert.Equal(t, Status{State: StatusWorking}, s.ProgramStatus(), name)
	}

	// A pair that breaks the rules is skipped, a key nobody knows is passed over, and the last of a pair's twins stands.
	said(s, "state=blocked:kind=mood:app=two words:future=1:BAD=1:state=done:app=one:app=two")
	assert.Equal(t, Status{State: StatusDone, App: "two"}, s.ProgramStatus())
	said(s, "state=blocked:kind=mood")
	assert.Equal(t, Status{State: StatusBlocked}, s.ProgramStatus(), "a kind nobody knows is no kind")
	said(s, "state=done:kind=question")
	assert.Equal(t, Status{State: StatusDone}, s.ProgramStatus(), "only a blocked program has a kind")
}

func TestRecordsUnderIdsReadAsOne(t *testing.T) {
	s := New(20, 2, Options{})
	said(s, "state=done:id=east")
	assert.Equal(t, StatusDone, s.ProgramStatus().State)
	said(s, "state=working:id=west/db")
	assert.Equal(t, StatusWorking, s.ProgramStatus().State, "work in hand comes before work that is done")
	said(s, "state=idle")
	assert.Equal(t, StatusIdle, s.ProgramStatus().State, "the record with no id stands for the program")
	said(s, "state=blocked:kind=question:id=west/db/shard")
	assert.Equal(t, Status{State: StatusBlocked, Kind: "question"}, s.ProgramStatus(), "a record that is blocked comes first")

	// A clear takes a record and the records under it, and no other.
	said(s, "state=clear:id=west")
	assert.Equal(t, StatusIdle, s.ProgramStatus().State)
	said(s, "state=clear:id=")
	assert.Len(t, s.statuses, 2, "a clear with an id that breaks the rules clears nothing")
	said(s, "state=clear")
	assert.Empty(t, s.statuses)

	for i := range maxStatusRecs + 5 {
		said(s, "state=done:id=n"+strings.Repeat("x", i%30)+"/"+strings.Repeat("y", i/30+1))
	}
	assert.Len(t, s.statuses, maxStatusRecs, "a screen keeps no more records than its limit")
}

func TestAPromptEndsTheWorkInHand(t *testing.T) {
	s := New(20, 2, Options{})
	said(s, "state=working")
	said(s, "state=blocked:id=sub")
	said(s, "state=done:id=old")
	s.Write([]byte("\x1b]133;A\x07$ "))
	assert.Equal(t, Status{State: StatusDone}, s.ProgramStatus(), "a record of work that is done stays for its user")
	assert.Len(t, s.statuses, 1)
}

func TestATerminalAnswersTheQuestionAboutProgramStatus(t *testing.T) {
	s := New(20, 2, Options{})
	var replies []string
	s.OnReply(func(b []byte) { replies = append(replies, string(b)) })
	said(s, "?")
	s.Write([]byte("\x1b]7501; ? \x07"))
	assert.Equal(t, []string{
		"\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\",
		"\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x07",
	}, replies, "the answer ends the way the question did")
	assert.Equal(t, Status{}, s.ProgramStatus())
}
