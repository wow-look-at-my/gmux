// shell.go holds what a program tells the terminal about its work: prompt marks, notifications and progress.
package vt

import (
	"strconv"
	"strings"
)

// maxNote is the most bytes a notification carries.
const maxNote = 1024

// The states of a progress report.
const (
	ProgressNone = iota
	ProgressRunning
	ProgressError
	ProgressUnknown
	ProgressPaused
)

// Progress is how far a program says its task is.
type Progress struct {
	State   int
	Percent int
}

// Progress returns the progress the program reported last.
func (s *Screen) Progress() Progress { return s.progress }

// OnProgress sets the function called when the program reports its progress.
func (s *Screen) OnProgress(fn func(Progress)) { s.onProgress = fn }

// OnNotify sets the function called when the program asks for a notification. The title is "" when it gave none.
func (s *Screen) OnNotify(fn func(title, body string)) { s.onNotify = fn }

// Exit returns the status of the last command a shell reported the end of. ok is false while there is none.
func (s *Screen) Exit() (code int, ok bool) { return s.exit, s.exited }

// shellMark runs a shell integration mark: a prompt starts, a command's output starts, or a command ended.
func (s *Screen) shellMark(data string) {
	kind, rest, _ := strings.Cut(data, ";")
	switch kind {
	case "A":
		s.mark |= MarkPrompt
		s.endStatus()
	case "C":
		s.mark |= MarkOutput
		s.exited = false
	case "D":
		s.mark |= MarkEnd
		status, _, _ := strings.Cut(rest, ";")
		code, err := strconv.Atoi(status)
		s.exit, s.exited = code, err == nil
	}
	s.dirty = true
}

// placeMark gives the marks that wait for a cell to the cell printed.
func (s *Screen) placeMark(c *Cell) {
	c.mark, s.mark = s.mark, 0
}

// notify hands a notification on, cut to a size a status line can carry.
func (s *Screen) notify(title, body string) {
	if s.onNotify == nil || body == "" && title == "" {
		return
	}
	cut := func(text string) string {
		if len(text) > maxNote {
			text = strings.ToValidUTF8(text[:maxNote], "")
		}
		return text
	}
	s.onNotify(cut(title), cut(body))
}

// conemu runs the command that is a notification, or a progress report when it starts with the number for one.
func (s *Screen) conemu(data string) {
	fields := strings.Split(data, ";")
	if _, err := strconv.Atoi(fields[0]); err != nil || len(fields) == 1 {
		s.notify("", data)
		return
	}
	if fields[0] != "4" {
		return
	}
	next := Progress{Percent: s.progress.Percent}
	next.State, _ = strconv.Atoi(fields[1])
	if next.State < ProgressNone || next.State > ProgressPaused {
		return
	}
	if len(fields) > 2 && fields[2] != "" {
		percent, _ := strconv.Atoi(fields[2])
		next.Percent = min(max(percent, 0), 100)
	}
	if next.State == ProgressNone {
		next.Percent = 0
	}
	if next == s.progress {
		return
	}
	s.progress = next
	if s.onProgress != nil {
		s.onProgress(next)
	}
}

// desktopNotify runs the notify command of the form that carries a title.
func (s *Screen) desktopNotify(data string) {
	fields := strings.SplitN(data, ";", 3)
	if fields[0] != "notify" || len(fields) < 2 {
		return
	}
	body := ""
	if len(fields) > 2 {
		body = fields[2]
	}
	s.notify(fields[1], body)
}
