// status.go holds what the program in a pane says it does, and the queue of the panes that wait for their user.

package mux

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/layout"
	"github.com/wow-look-at-my/go-tmux/vt"
)

// Status is what the program in a pane does, as far as its user has to care. A greater status is the more urgent.
type Status int

const (
	// Idle is a program that said nothing, or that has no work.
	Idle Status = iota
	// Working is a program that does what its user asked.
	Working
	// Waiting is a program that is done, and waits for what its user says next.
	Waiting
	// Asking is a program that stopped in its work for an answer.
	Asking
)

var statusNames = []string{"idle", "working", "waiting", "asking"}

func (s Status) String() string {
	if s < 0 || int(s) >= len(statusNames) {
		return statusNames[Idle]
	}
	return statusNames[s]
}

// ParseStatus reads a status by its name.
func ParseStatus(name string) (Status, bool) {
	at := slices.Index(statusNames, name)
	return Status(max(at, 0)), at >= 0
}

// Waits reports whether the program can not go on without its user.
func (s Status) Waits() bool { return s == Waiting || s == Asking }

// answerGrace is how long a pane counts as working after its user answered it.
const answerGrace = 45 * time.Second

// quietLimit is how long a program that works can say and draw nothing, outside of a step it said can take long.
const quietLimit = 2 * time.Minute

// Report is what a program says about itself.
type Report struct {
	Status Status
	// Hold says the program starts a step that can take long with nothing to say: a tool, a build.
	Hold bool
	// Stamp is when the program made the report, in nanoseconds. Zero is a report that is the newest.
	Stamp int64
	// Note is what the program waits for, in its own words.
	Note string
}

// paneStatus is what a pane's program said last, and the pane's place in the queue. Pane.statusMu guards it, and
// nothing else is locked or called while that is held.
type paneStatus struct {
	now Status
	// since is when the pane came to its status. A pane that waits has its place in the queue by it.
	since time.Time
	// stamp is the time the program put on its newest report.
	stamp int64
	// heard is when the program reported last, or when its user answered it.
	heard time.Time
	hold  bool
	// guess is set from the user's answer until the program says what it does. back is the status before the answer.
	guess bool
	back  Status
	// told is set while the status is what the program said. It is unset for a status read off the terminal.
	told bool
	// who is the name of the program that reports, once a refresh read it.
	who  string
	note string
	// rang is when a bell or a notification put the pane in the queue.
	rang time.Time
	// asleep keeps the pane out of the queue: until a time, or until its user answers it when the time is zero.
	asleep bool
	until  time.Time
	// byHand is set on a pane its user put in the queue. No program says when the wait is over.
	byHand bool
}

// noteLimit is the most of a program's is kept.
const noteLimit = 120

// cleanNote makes a program's note one short line.
func cleanNote(note string) string {
	note = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(note, ""))
	if runes := []rune(note); len(runes) > noteLimit {
		note = string(runes[:noteLimit])
	}
	return strings.TrimSpace(note)
}

// saveStatus writes what the program said it does into a saved pane.
func (p *Pane) saveStatus(saved *SavedPane) {
	p.statusMu.Lock()
	defer p.statusMu.Unlock()
	if st := p.status; st.told && !st.guess {
		saved.Status, saved.Hold, saved.Note = st.now.String(), st.hold, st.note
	}
}

// restoreStatus gives a pane the status a saved pane holds. The time in the queue starts again.
func (p *Pane) restoreStatus(saved SavedPane, now time.Time) {
	status, ok := ParseStatus(saved.Status)
	if !ok || status == Idle {
		return
	}
	p.statusMu.Lock()
	p.status = paneStatus{now: status, since: now, heard: now, hold: saved.Hold, told: true, note: saved.Note}
	p.statusMu.Unlock()
}

// Say takes what a program says about the pane it runs in. A report older than the newest one is dropped.
func (m *Mux) Say(p *Pane, r Report) {
	now := m.now()
	r.Note = cleanNote(r.Note)
	p.statusMu.Lock()
	st := &p.status
	if r.Stamp != 0 && r.Stamp < st.stamp {
		p.statusMu.Unlock()
		return
	}
	st.stamp = max(st.stamp, r.Stamp)
	changed := st.now != r.Status || st.note != r.Note
	arrived := st.now != r.Status && r.Status.Waits()
	if st.now != r.Status {
		st.since = now
	}
	st.now, st.note, st.hold, st.guess, st.heard, st.byHand = r.Status, r.Note, r.Hold, false, now, false
	st.told = r.Status != Idle
	if !st.told {
		st.who = ""
	}
	p.statusMu.Unlock()
	if changed {
		p.tell(Event{Kind: Changed})
	}
	if arrived {
		p.once(Event{Kind: Waits, Pane: p, Title: r.Status.String(), Text: r.Note})
	}
}

// Answered tells the multiplexer that a user answered a pane: the key that sends a line, or that picks a choice.
// The pane leaves the queue at once, before its program says that it works again. It reports whether the pane
// waited.
func (m *Mux) Answered(p *Pane) bool {
	now := m.now()
	p.statusMu.Lock()
	st := &p.status
	if !st.now.Waits() {
		p.statusMu.Unlock()
		return false
	}
	if st.byHand {
		// No program reports on a pane its user put in the queue: the answer is the end of the wait.
		*st = paneStatus{stamp: st.stamp, since: now}
	} else {
		st.back, st.now, st.guess, st.hold = st.now, Working, true, false
	}
	st.since, st.heard = now, now
	st.asleep, st.until = false, time.Time{}
	p.statusMu.Unlock()
	p.tell(Event{Kind: Changed})
	return true
}

// settle brings the status up to a time. A pane leaves its snooze. A program that works and went quiet waits. A
// status left by a program that is gone is dropped. name is the program in the foreground. It reports whether
// anything changed.
func (p *Pane) settle(now time.Time, name string) bool {
	drew, rings := p.drew.Swap(false), p.belled.Load()
	p.statusMu.Lock()
	defer p.statusMu.Unlock()
	st := &p.status
	changed := false
	// A pane that rang takes its place in the queue from the first look after the bell.
	if rings == st.rang.IsZero() {
		st.rang = time.Time{}
		if rings {
			st.rang = now
		}
	}
	if drew {
		// A program that draws is not quiet.
		st.heard = now
	}
	if st.asleep && !st.until.IsZero() && !now.Before(st.until) {
		st.asleep, st.until, changed = false, time.Time{}, true
	}
	if !st.told {
		return changed
	}
	if st.who == "" {
		st.who = name
	} else if name != "" && name != st.who {
		// Another program has the terminal now. The one that reported left without a word.
		*st = paneStatus{stamp: st.stamp, since: now, asleep: st.asleep, until: st.until}
		return true
	}
	if st.now != Working {
		return changed
	}
	quiet := now.Sub(st.heard)
	switch {
	case st.guess && quiet > answerGrace:
		st.now, st.guess, st.since = st.back, false, now
	case !st.guess && !st.hold && quiet > quietLimit:
		st.now, st.since = Waiting, now
	default:
		return changed
	}
	return true
}

// progressed reads a status off the progress a program reports, for a program that says nothing else. A task that
// ends out of sight puts the pane in the queue, as a bell does.
func (p *Pane) progressed(progress vt.Progress) {
	next := Idle
	if progress.State == vt.ProgressRunning || progress.State == vt.ProgressUnknown {
		next = Working
	}
	p.statusMu.Lock()
	st := &p.status
	if st.told || st.now == next {
		p.statusMu.Unlock()
		return
	}
	st.now = next
	p.statusMu.Unlock()
	if next == Idle {
		p.mark()
	}
}

// Flag puts a pane in the queue for its user, who has something to do there. The user's answer takes it out.
func (m *Mux) Flag(p *Pane) {
	m.Say(p, Report{Status: Waiting})
	p.statusMu.Lock()
	p.status.byHand = true
	p.statusMu.Unlock()
}

// Snooze keeps a pane out of the queue for a time. A time below zero keeps it out until its user answers it, and
// zero puts it back.
func (m *Mux) Snooze(p *Pane, d time.Duration) {
	p.statusMu.Lock()
	st := &p.status
	st.asleep, st.until = d != 0, time.Time{}
	if d > 0 {
		st.until = m.now().Add(d)
	}
	p.statusMu.Unlock()
	p.tell(Event{Kind: Changed})
}

// Skip puts a pane at the back of the queue.
func (m *Mux) Skip(p *Pane) {
	now := m.now()
	p.statusMu.Lock()
	p.status.since, p.status.rang = now, now
	p.statusMu.Unlock()
	p.tell(Event{Kind: Changed})
}

// Dismiss takes a pane out of the queue, whatever put it there.
func (m *Mux) Dismiss(p *Pane) {
	p.belled.Store(false)
	p.statusMu.Lock()
	p.status = paneStatus{stamp: p.status.stamp, since: m.now()}
	p.statusMu.Unlock()
	p.tell(Event{Kind: Changed})
}

// Waiter is one pane of the queue.
type Waiter struct {
	Pane    *Pane
	Session *Session
	// In names the session, and Window the window that holds the pane.
	In, Window string
	// Status is Idle for a pane that only rang its bell.
	Status  Status
	Since   time.Time
	Note    string
	Command string
	// Asleep is set on a pane that waits and is snoozed. Until is when it comes back, or zero.
	Asleep bool
	Until  time.Time
}

// urgent is the status a pane shows on a bar: its own, but a snoozed pane does not wait.
func (p *Pane) urgent() Status {
	p.statusMu.Lock()
	defer p.statusMu.Unlock()
	if p.status.asleep && p.status.now.Waits() {
		return Idle
	}
	return p.status.now
}

// urgent is the most urgent status of the panes of a window. The caller holds the multiplexer's lock.
func (w *Window) urgent() Status {
	status := Idle
	for _, p := range w.panes {
		status = max(status, p.urgent())
	}
	return status
}

// Queue lists the panes that wait for their user, the one to go to first at
// the front: a pane that asks. Then the pane that has waited longest.
func (m *Mux) Queue() []Waiter {
	return slices.DeleteFunc(m.waiters(), func(w Waiter) bool { return w.Asleep })
}

// Snoozed lists the panes that wait and are kept out of the queue.
func (m *Mux) Snoozed() []Waiter {
	return slices.DeleteFunc(m.waiters(), func(w Waiter) bool { return !w.Asleep })
}

// waiters is every pane that waits, in the order of the queue.
func (m *Mux) waiters() []Waiter {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Waiter
	seen := set.New[*Pane]()
	for _, s := range m.sessions {
		for _, w := range s.windows {
			for _, id := range w.order() {
				p := w.panes[id]
				// A pane that several windows show is listed with its own.
				if p == nil || p.window != w || seen.Contains(p) {
					continue
				}
				seen.Add(p)
				p.statusMu.Lock()
				st := p.status
				p.statusMu.Unlock()
				entry := Waiter{
					Pane: p, Session: s, In: s.Name, Window: w.Name, Status: st.now, Since: st.since, Note: st.note,
					Command: p.commandName(), Asleep: st.asleep, Until: st.until,
				}
				switch {
				case st.now.Waits():
				case p.belled.Load():
					entry.Status, entry.Since = Idle, st.rang
				default:
					continue
				}
				out = append(out, entry)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Waiter) int {
		if asks := (b.Status == Asking); asks != (a.Status == Asking) {
			if asks {
				return 1
			}
			return -1
		}
		return a.Since.Compare(b.Since)
	})
	return out
}

// Reveal brings a pane on screen in its own session: its window, its tab and the focus. It returns that session, or
// nil for a pane that is gone.
func (m *Mux) Reveal(p *Pane) *Session {
	m.mu.Lock()
	w := p.window
	if w == nil || !m.alive(w.session) || w.panes[layout.ID(p.ID)] != p {
		m.mu.Unlock()
		return nil
	}
	s := w.session
	m.mu.Unlock()
	m.FocusPane(s, p)
	return s
}

// Status is what the pane's program does, with what it waits for.
func (p *Pane) Status() (status Status, note string) {
	p.statusMu.Lock()
	defer p.statusMu.Unlock()
	return p.status.now, p.status.note
}
