// link.go holds the link: one connection to one host, kept alive.

// Package link keeps one connection from this machine to one other host alive. A link runs a transport process,
// hands its pipes to a protocol driver, shows its terminal as a console. It starts it again after any failure, at
// one fixed interval, until the user stops it.
package link

import (
	"context"
	"io"
	"sync"
	"time"
)

// Driver speaks a protocol over a connected transport.
type Driver interface {
	// Command is the command the transport runs on the host for one connection.
	Command() []string
	// Run speaks the protocol until the connection ends. in is the remote command's output and out is its input.
	Run(ctx context.Context, in io.Reader, out io.Writer, up func()) error
}

// Phase is where a link is in its life.
type Phase uint8

const (
	Idle       Phase = iota // not started, or stopped by the user
	Connecting              // the transport runs and the other side has not answered.
	Up
	Retrying // the last attempt failed; the link starts again by itself
)

// Failure is why a connection ended.
type Failure uint8

const (
	None     Failure = iota
	Network          // the host was out of reach
	Auth             // the host refused the sign-in
	Missing          // the remote command does not exist on the host
	Protocol         // the driver gave up on what the other side said
	Unknown
)

// State is what a link reports.
type State struct {
	Phase Phase
	// Since is when the link came up, or went down. Attempts that fail one after another keep it.
	Since   time.Time
	Failure Failure
	// Message is one short line for the user: the last line the transport wrote, or what the link did.
	Message string
	// Prompt is set while the other side has not answered and the transport may wait for the user.
	Prompt bool
	// EverUp is set once the link was up.
	EverUp bool
}

// Options configure a link.
type Options struct {
	Name      string
	Transport Transport
	Driver    Driver
	// Notify receives each new state. It is called with no lock held and must not block.
	Notify func(State)
	// Wake is called when the console drew something. It must not block.
	Wake func()
	// Retry is the fixed time between starts after a failure. Zero is DefaultRetry.
	Retry time.Duration
	// Patience is how long a transport that wrote nothing may run before the other side answers. Zero is DefaultPatience.
	Patience time.Duration
	// Gate, when set, lets one link at a time sign in to the host.
	Gate *Gate
	// SignInRest is how long an ssh that signs in by itself waits after a sign-in that may have asked the user.
	SignInRest time.Duration
}

// DefaultRetry is the time between starts when Options.Retry is zero.
const DefaultRetry = 3 * time.Second

// DefaultSignInRest is the rest when Options.SignInRest is zero.
const DefaultSignInRest = time.Minute

// DefaultPatience is how long a silent transport may run when Options.Patience is zero.
const DefaultPatience = 20 * time.Second

// Link keeps one connection to one host alive.
type Link struct {
	o       Options
	console *Console

	mu    sync.Mutex
	state State
	// queue holds the states Notify has not received yet, and sending is set while a goroutine hands them over.
	queue   []State
	sending bool
	closed  bool
	// cur is the attempt that owns the state. last is the newest attempt, which the next one waits for.
	cur, last *attempt
	// retry is the armed retry timer, and retryGen names the one that may still start an attempt.
	retry    *time.Timer
	retryGen int
	// attempts counts the attempt goroutines, which Close waits for.
	attempts sync.WaitGroup
	// awaitExit waits for a transport's leader to exit. A test replaces it.
	awaitExit func(pid int) error
}

// New makes a link. It stays Idle until Connect.
func New(o Options) *Link {
	if o.Retry <= 0 {
		o.Retry = DefaultRetry
	}
	if o.Patience <= 0 {
		o.Patience = DefaultPatience
	}
	if o.SignInRest <= 0 {
		o.SignInRest = DefaultSignInRest
	}
	if o.Gate == nil {
		o.Gate = NewGate()
	}
	l := &Link{o: o, state: State{Phase: Idle, Since: time.Now()}, awaitExit: awaitExit}
	l.console = newConsole(l)
	return l
}

// Connect starts the link, or starts it again at once when it retries.
func (l *Link) Connect() {
	l.mu.Lock()
	defer l.unlock()
	if l.closed {
		return
	}
	switch l.state.Phase {
	case Idle, Retrying:
		l.startLocked()
	case Connecting:
		if l.cur != nil {
			l.cur.hurry()
		}
	}
}

// Disconnect stops the link. It stays Idle until Connect.
func (l *Link) Disconnect() {
	l.mu.Lock()
	defer l.unlock()
	if l.closed {
		return
	}
	l.stopLocked()
	if l.state.Phase != Idle {
		l.setLocked(State{Phase: Idle, Message: "disconnected", EverUp: l.state.EverUp})
	}
}

// Close stops the link for good and closes its console. It returns once the transport is gone.
func (l *Link) Close() {
	l.mu.Lock()
	if !l.closed {
		l.closed = true
		l.stopLocked()
		l.setLocked(State{Phase: Idle, Message: "closed", EverUp: l.state.EverUp})
	}
	l.unlock()
	l.attempts.Wait()
	l.console.close()
}

// State is the link's current state.
func (l *Link) State() State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

// Console is the terminal of the link's transport.
func (l *Link) Console() *Console { return l.console }

// setLocked makes s the state and queues it for Notify. A zero Since is now. The caller holds the lock.
func (l *Link) setLocked(s State) {
	if s.Since.IsZero() {
		s.Since = time.Now()
	}
	l.state = s
	if l.o.Notify != nil {
		l.queue = append(l.queue, s)
	}
}

// unlock releases the lock and hands queued states to Notify. One goroutine at a time hands them over, so Notify
// sees them in order.
func (l *Link) unlock() {
	if l.sending || len(l.queue) == 0 {
		l.mu.Unlock()
		return
	}
	l.sending = true
	for len(l.queue) > 0 {
		s := l.queue[0]
		l.queue = l.queue[1:]
		l.mu.Unlock()
		l.o.Notify(s)
		l.mu.Lock()
	}
	l.sending = false
	l.mu.Unlock()
}

// startLocked starts a new attempt. An attempt after a failure keeps the failure's message and time. The caller
// holds the lock.
func (l *Link) startLocked() {
	l.stopRetryLocked()
	s := State{Phase: Connecting, Message: "connecting", EverUp: l.state.EverUp}
	if l.state.Phase == Retrying {
		s.Failure, s.Message, s.Since = l.state.Failure, l.state.Message, l.state.Since
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &attempt{
		link: l, prev: l.last, ctx: ctx, cancel: cancel,
		finished: make(chan struct{}), inSignal: make(chan struct{}, 1), hurried: make(chan struct{}),
	}
	l.cur, l.last = a, a
	l.setLocked(s)
	l.attempts.Add(1)
	go a.run()
}

// stopLocked ends the current attempt and any retry. The attempt cleans up by itself and reports nothing. The
// caller holds the lock.
func (l *Link) stopLocked() {
	l.stopRetryLocked()
	if l.cur != nil {
		l.cur.cancel()
		l.cur = nil
	}
}

func (l *Link) stopRetryLocked() {
	if l.retry != nil {
		l.retry.Stop()
		l.retry = nil
	}
	l.retryGen++
}

// finish reports how an attempt ended, unless the link has moved on from it, and arms the retry. Every failure
// class retries. Only Disconnect stops a link, and a prompt of the next attempt waits for the user.
func (l *Link) finish(a *attempt, failure Failure, message string) {
	l.mu.Lock()
	defer l.unlock()
	if l.closed || l.cur != a {
		return
	}
	l.cur = nil
	s := State{Phase: Retrying, Failure: failure, Message: message, EverUp: l.state.EverUp}
	if !a.up {
		// The link was down before this attempt too.
		s.Since = l.state.Since
	}
	l.stopRetryLocked()
	gen := l.retryGen
	l.retry = time.AfterFunc(l.o.Retry, func() { l.retryFired(gen) })
	l.setLocked(s)
}

// retryFired starts the attempt a retry timer was armed for, unless the link has moved on.
func (l *Link) retryFired(gen int) {
	l.mu.Lock()
	defer l.unlock()
	if l.closed || gen != l.retryGen || l.state.Phase != Retrying {
		return
	}
	l.retry = nil
	l.startLocked()
}

// up marks the link up: the driver heard the other side.
func (l *Link) up(a *attempt) {
	l.mu.Lock()
	defer l.unlock()
	if a.up {
		return
	}
	a.up = true
	if l.cur == a {
		l.setLocked(State{Phase: Up, Message: "connected", EverUp: true})
	}
}

// wrote records output the transport wrote to its terminal. The first output of an attempt that is not up yet
// raises the prompt.
func (l *Link) wrote(a *attempt, b []byte) {
	l.mu.Lock()
	defer l.unlock()
	a.wrote = true
	a.tail = append(a.tail, b...)
	if extra := len(a.tail) - tailMax; extra > 0 {
		a.tail = append(a.tail[:0], a.tail[extra:]...)
	}
	if l.cur == a && l.state.Phase == Connecting && !l.state.Prompt {
		s := l.state
		s.Prompt = true
		if line := lastLine(a.tail); line != "" {
			s.Message = line
		}
		l.setLocked(s)
	}
}

// quiet reports whether an attempt is not up and its transport has written nothing.
func (l *Link) quiet(a *attempt) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !a.up && !a.wrote
}

// isUp reports whether the driver heard the other side in an attempt.
func (l *Link) isUp(a *attempt) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return a.up
}

// input types into the running transport's terminal. On a stopped link, a carriage return or a line feed connects
// again.
func (l *Link) input(b []byte) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	if a := l.cur; a != nil && a.running {
		a.queue(b)
		l.mu.Unlock()
		return
	}
	// Enter also starts a sign-in that rests.
	asks := l.state.Phase == Idle || l.state.Phase == Connecting
	l.mu.Unlock()
	for _, c := range b {
		if asks && (c == '\r' || c == '\n') {
			l.Connect()
			return
		}
	}
}

// wake tells the host the console drew.
func (l *Link) wake() {
	if l.o.Wake != nil {
		l.o.Wake()
	}
}
