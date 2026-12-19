// gate.go holds the gate: one sign-in to a host at a time.

package link

import (
	"context"
	"sync"
)

// Gate lets one transport at a time sign in to a host. The links to one host share one gate.
type Gate struct {
	turn chan struct{}

	mu    sync.Mutex
	links []*Link
}

// NewGate makes a gate that no link holds.
func NewGate() *Gate { return &Gate{turn: make(chan struct{}, 1)} }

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
	var once sync.Once
	return func() { once.Do(func() { <-g.turn }) }
}
