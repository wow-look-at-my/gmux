// gate.go holds the gate: one sign-in to a host at a time.

package link

import (
	"context"
	"sync"
)

// Gate lets one transport at a time sign in to a host. The links to one host share one gate.
type Gate struct{ turn chan struct{} }

// NewGate makes a gate that no link holds.
func NewGate() *Gate { return &Gate{turn: make(chan struct{}, 1)} }

// enter waits for the turn and returns the function that gives it back. A second call of that function does
// nothing. enter returns nil when ctx is done first.
func (g *Gate) enter(ctx context.Context) func() {
	select {
	case g.turn <- struct{}{}:
	case <-ctx.Done():
		return nil
	}
	var once sync.Once
	return func() { once.Do(func() { <-g.turn }) }
}
