// prompt.go holds what a pane does with the marks a shell leaves: a jump between prompts, and a command's output.

package mux

import (
	"strings"

	"github.com/wow-look-at-my/go-tmux/vt"
)

// marked is the first column of a text line that carries one of the marks, or negative.
func (p *Pane) marked(line int, marks vt.Mark) int {
	for x, c := range p.cells(line) {
		if c.Mark()&marks != 0 {
			return x
		}
	}
	return -1
}

// Marked reports whether a shell marked a prompt anywhere in the pane's text.
func (p *Pane) Marked() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for line := range p.lines() {
		if p.marked(line, vt.MarkPrompt) >= 0 {
			return true
		}
	}
	return false
}

// lines is how many text lines the pane holds: its history and its screen. The caller holds the lock.
func (p *Pane) lines() int { return p.screen.HistoryLen() + p.rows }

// JumpPrompt moves the view to the prompt before the top of the view, or to the one after it. It reports whether
// the view moved. A shell that marks no prompt gives it nothing to move to.
func (p *Pane) JumpPrompt(step int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	history := p.screen.HistoryLen()
	top := history - p.offset
	target := -1
	if step < 0 {
		for line := top - 1; line >= 0 && target < 0; line-- {
			if p.marked(line, vt.MarkPrompt) >= 0 {
				target = line
			}
		}
	} else {
		for line := top + 1; line < p.lines() && target < 0; line++ {
			if p.marked(line, vt.MarkPrompt) >= 0 {
				target = line
			}
		}
		if target < 0 {
			// Past the last prompt is the live screen.
			target = history
		}
	}
	if target < 0 {
		return false
	}
	offset := max(0, history-target)
	moved := offset != p.offset
	p.offset = offset
	return moved
}

// LastOutput is what the last command that finished printed. It is empty for a shell that marks no output.
func (p *Pane) LastOutput() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	total := p.lines()
	// The newest output mark starts the output, and the next prompt or command end after it is past its end.
	start := Point{Line: -1}
	for line := total - 1; line >= 0 && start.Line < 0; line-- {
		cells := p.cells(line)
		for x := len(cells) - 1; x >= 0; x-- {
			if cells[x].Mark()&vt.MarkOutput != 0 {
				start = Point{X: x, Line: line}
				break
			}
		}
	}
	if start.Line < 0 {
		return ""
	}
	past := Point{Line: total}
	for line := start.Line; line < total && past.Line == total; line++ {
		for x, c := range p.cells(line) {
			at := Point{X: x, Line: line}
			if c.Mark()&(vt.MarkPrompt|vt.MarkEnd) != 0 && !at.before(start) {
				past = at
				break
			}
		}
	}
	if past == start {
		return ""
	}
	end := Point{X: past.X - 1, Line: past.Line}
	if past.X == 0 {
		end = Point{X: max(0, len(p.cells(past.Line-1))-1), Line: past.Line - 1}
	}
	return strings.TrimRight(p.text(start, end), "\n ")
}
