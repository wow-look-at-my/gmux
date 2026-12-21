// link.go holds the link: one connection to one host, kept alive.

// Package link keeps one connection from this machine to one other host alive. A link runs a transport process,
// hands its pipes to a protocol driver, shows its terminal as a console. It starts it again after any failure, at
// one fixed interval, until the user stops it.
package link

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// Driver speaks a protocol over a connected transport.
type Driver interface {
	// Command is the command the transport runs on the host for one connection.
	Command() []string
	// Run speaks the protocol until the connection ends. in is the remote command's output and out is its input.
	Run(ctx context.Context, in io.Reader, out io.Writer, up func()) error
}

// ErrAgain is what a driver's Run returns when the other side ended a connection that worked.
var ErrAgain = errors.New("the other side ended the connection: the next one starts at once")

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
	// Status is the status the transport of a failed attempt exited with by itself.
	Status int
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
	// Resume, when set, runs in place of Connect when the user's enter key starts a stopped link. It must call Connect.
	Resume func()
}

// DefaultRetry is the time between starts when Options.Retry is zero.
const DefaultRetry = 3 * time.Second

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
	// carried reports whether a connection there is already carries the next try, so the try signs in nowhere.
	carried func(ctx context.Context) bool
	// walks is set after a try that rode a connection, until a try comes up. The next try then takes its turn.
	walks atomic.Bool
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
	l := &Link{o: o, state: State{Phase: Idle, Since: time.Now()}, awaitExit: awaitExit}
	l.carried = l.masterCarries
	if o.Gate != nil {
		o.Gate.join(l)
	}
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
	if l.o.Gate != nil {
		l.o.Gate.leave(l)
	}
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
		finished: make(chan struct{}), inSignal: make(chan struct{}, 1), status: -1,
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
	if a.again {
		l.startLocked()
		return
	}
	s := State{Phase: Retrying, Failure: failure, Message: message, EverUp: l.state.EverUp, Status: a.status}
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
	if a.up {
		l.mu.Unlock()
		return
	}
	a.up = true
	l.walks.Store(false)
	if l.cur == a {
		l.setLocked(State{Phase: Up, Message: "connected", EverUp: true})
	}
	l.unlock()
	if l.o.Gate != nil {
		// The host answers now, so the links that wait to try it again try at once.
		l.o.Gate.wake(l)
	}
}

// again starts a link that waits for its next try. A link the user stopped stays stopped.
func (l *Link) again() {
	l.mu.Lock()
	defer l.unlock()
	if !l.closed && l.state.Phase == Retrying {
		l.startLocked()
	}
}

// masterCarries reports whether a control master of an ssh transport runs, and so carries the next try.
func (l *Link) masterCarries(ctx context.Context) bool {
	if l.o.Transport.Kind != "ssh" || l.o.Transport.CheckMaster() == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, masterCheckWait)
	defer cancel()
	return l.o.Transport.MasterRuns(ctx) && ctx.Err() == nil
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
// again: this link, or all that Options.Resume starts.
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
	stopped := l.state.Phase == Idle
	l.mu.Unlock()
	for _, c := range b {
		if stopped && (c == '\r' || c == '\n') {
			if l.o.Resume != nil {
				l.o.Resume()
			} else {
				l.Connect()
			}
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
