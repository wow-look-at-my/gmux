// Package prs finds the pull request of the branch a directory has checked out, and how its checks stand. It reads
// the branch from the files of the checkout and asks GitHub through the gh command, one question for every
// checkout at a time.
package prs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/pty"
)

// The times of a tracker.
const (
	// lookEvery is the least time between looks at the checkouts.
	lookEvery = 3 * time.Second
	// freshFor is how long an answer stands before the checkout is asked about again.
	freshFor = time.Minute
	// askGap is the least time between questions, and the time to the next one after a question failed.
	askGap = 10 * time.Second
	// staleAfter is how old an answer can be and still be shown. GitHub out of reach leaves no old state on a bar.
	staleAfter = 5 * time.Minute
	// askLimit bounds one question.
	askLimit = 30 * time.Second
	// maxAsked is the most checkouts one question asks about.
	maxAsked = 20
)

// Asker sends one GraphQL query with its variables to GitHub, and returns the answer.
type Asker func(ctx context.Context, query string, vars map[string]string) ([]byte, error)

// Options configure a tracker.
type Options struct {
	// Ask asks GitHub. Nil runs the gh command.
	Ask Asker
	// Now is the clock. Nil is the time.
	Now func() time.Time
	// Logf receives what the tracker has to say. Nil discards it.
	Logf func(format string, args ...any)
}

// entry is what GitHub said of one checkout, and when.
type entry struct {
	pr    PR
	found bool
	at    time.Time
}

// Tracker keeps the pull request of each checkout that is watched.
type Tracker struct {
	opts Options

	mu     sync.Mutex
	looked time.Time
	dirs   map[string]Checkout
	known  map[Checkout]entry
	asking bool
	asked  time.Time
	// said is the last failure that went to the log, so that the same one goes there one time.
	said   string
	ctx    context.Context
	cancel context.CancelFunc
}

// New makes a tracker. Nothing is asked until Watch names a checkout.
func New(opts Options) *Tracker {
	if opts.Ask == nil {
		opts.Ask = gh
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	t := &Tracker{opts: opts, dirs: map[string]Checkout{}, known: map[Checkout]entry{}}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	return t
}

// Close ends a question that is on its way.
func (t *Tracker) Close() { t.cancel() }

// Watch names the directories whose pull requests are wanted now. It never waits for GitHub: a question that is
// due goes out apart, and For has its answer later. A call that comes sooner than the last look allows does nothing.
func (t *Tracker) Watch(dirs []string) {
	now := t.opts.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.looked.IsZero() && now.Sub(t.looked) < lookEvery {
		return
	}
	t.looked = now
	t.dirs = map[string]Checkout{}
	wanted := set.New[Checkout]()
	var due []Checkout
	for _, dir := range dirs {
		c, ok := Find(dir)
		if !ok {
			continue
		}
		t.dirs[dir] = c
		if wanted.Contains(c) {
			continue
		}
		wanted.Add(c)
		if e, known := t.known[c]; !known || now.Sub(e.at) >= freshFor {
			due = append(due, c)
		}
	}
	for c, e := range t.known {
		if !wanted.Contains(c) && now.Sub(e.at) >= staleAfter {
			delete(t.known, c)
		}
	}
	if len(due) == 0 || t.asking || (!t.asked.IsZero() && now.Sub(t.asked) < askGap) {
		return
	}
	if len(due) > maxAsked {
		t.opts.Logf("pull requests: %d checkouts are due, and one question asks about %d", len(due), maxAsked)
		due = due[:maxAsked]
	}
	t.asking, t.asked = true, now
	go t.ask(due)
}

// ask sends one question and keeps the answer.
func (t *Tracker) ask(wanted []Checkout) {
	ctx, cancel := context.WithTimeout(t.ctx, askLimit)
	defer cancel()
	query, vars := question(wanted)
	data, err := t.opts.Ask(ctx, query, vars)
	found, ok := answer(data, wanted)
	now := t.opts.Now()

	t.mu.Lock()
	defer t.mu.Unlock()
	t.asking = false
	if !ok {
		// A checkout keeps what was known of it, until that is too old to show. The next question goes out after the gap.
		reason := "the answer holds no data"
		if err != nil {
			reason = err.Error()
		}
		if reason != t.said {
			t.said = reason
			t.opts.Logf("pull requests: GitHub gave no answer, so the bars show none: %s", reason)
		}
		return
	}
	t.said = ""
	for _, c := range wanted {
		pr, has := found[c]
		t.known[c] = entry{pr: pr, found: has, at: now}
	}
}

// For is the pull request of the branch a watched directory has checked out. ok is false for a branch with none,
// and for one GitHub has not answered about in a while.
func (t *Tracker) For(dir string) (PR, bool) {
	now := t.opts.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	c, ok := t.dirs[dir]
	if !ok {
		return PR{}, false
	}
	e := t.known[c]
	if !e.found || now.Sub(e.at) >= staleAfter {
		return PR{}, false
	}
	return e.pr, true
}

// gh asks GitHub through the gh command, as the user it is signed in as. gh writes an answer with a part missing
// to its output and fails, so the output counts when there is any.
func gh(ctx context.Context, query string, vars map[string]string) ([]byte, error) {
	path, err := exec.LookPath("gh")
	if err != nil {
		return nil, errors.New("the gh command is not on the PATH of the server")
	}
	args := []string{"api", "graphql", "-f", "query=" + query}
	for name, value := range vars {
		args = append(args, "-f", name+"="+value)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	out, err := pty.Output(cmd)
	var failed *exec.ExitError
	if errors.As(err, &failed) && len(failed.Stderr) > 0 {
		err = errors.New("gh: " + firstLine(string(failed.Stderr)))
	}
	return out, err
}

// firstLine is the first line of a text.
func firstLine(text string) string {
	for i, r := range text {
		if r == '\n' {
			return text[:i]
		}
	}
	return text
}
