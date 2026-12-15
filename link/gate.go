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

	mu sync.Mutex
	// rested is when the next sign-in that may ask the user can start.
	rested time.Time
}

// rest keeps the next sign-in that may ask the user from a start before d is over.
func (g *Gate) rest(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.rested = time.Now().Add(d)
}

// resting is how long the rest still lasts.
func (g *Gate) resting() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return time.Until(g.rested)
}

// NewGate makes a gate that no link holds.
func NewGate() *Gate { return &Gate{turn: make(chan struct{}, 1)} }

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
