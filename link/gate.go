// gate.go holds the gate: one sign-in to a host at a time.

package link

import (
	"context"
	"sync"
	"time"
)

// Gate lets one transport at a time sign in to a host. The links to one host share one gate.
type Gate struct {
	turn chan struct{}
	// pace is the least time between a sign-in that failed and the next one, of any link.
	pace time.Duration

	mu    sync.Mutex
	links []*Link
	// failed is when a sign-in through the gate last ended with no answer from the host.
	failed time.Time
}

// NewGate makes a gate that no link holds.
func NewGate() *Gate { return &Gate{turn: make(chan struct{}, 1)} }

// Paced makes a gate that lets one failed sign-in through in each pace, however many links wait at it.
func Paced(pace time.Duration) *Gate {
	g := NewGate()
	g.pace = pace
	return g
}

// missed records a sign-in that ended with no answer from the host.
func (g *Gate) missed() {
	g.mu.Lock()
	g.failed = time.Now()
	g.mu.Unlock()
}

// rest is how long the next sign-in still waits after the last one that failed.
func (g *Gate) rest() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pace <= 0 || g.failed.IsZero() {
		return 0
	}
	return g.pace - time.Since(g.failed)
}

// join adds a link to the links of the gate's host.
func (g *Gate) join(l *Link) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.links = append(g.links, l)
}

// leave takes a link out of the links of the gate's host.
func (g *Gate) leave(l *Link) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, other := range g.links {
		if other == l {
			g.links = append(g.links[:i:i], g.links[i+1:]...)
			return
		}
	}
}

// wake starts each other link of the host that waits for its next try. from is the link that came up.
func (g *Gate) wake(from *Link) {
	g.mu.Lock()
	links := append([]*Link(nil), g.links...)
	// The host answers, so the next sign-in waits for nothing.
	g.failed = time.Time{}
	g.mu.Unlock()
	for _, l := range links {
		if l != from {
			l.again()
		}
	}
}

// Enter waits for the turn and returns the function that gives it back. A second call of that function does
// nothing. Enter returns nil when ctx is done first.
func (g *Gate) Enter(ctx context.Context) func() {
	select {
	case g.turn <- struct{}{}:
	case <-ctx.Done():
		return nil
	}
	if rest := g.rest(); rest > 0 {
		wait := time.NewTimer(rest)
		defer wait.Stop()
		select {
		case <-wait.C:
		case <-ctx.Done():
			<-g.turn
			return nil
		}
	}
	var once sync.Once
	return func() { once.Do(func() { <-g.turn }) }
}
