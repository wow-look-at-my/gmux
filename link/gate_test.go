package link

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAGateLetsOneFailedSignInThroughInEachInterval(t *testing.T) {
	const pace = 200 * time.Millisecond
	g := Paced(pace)
	leave := g.Enter(context.Background())
	require.NotNil(t, leave)
	g.missed()
	leave()

	// The next link, whichever it is, waits out the interval before it signs in.
	start := time.Now()
	leave = g.Enter(context.Background())
	require.NotNil(t, leave)
	assert.GreaterOrEqual(t, time.Since(start), pace*3/4, "a second sign-in followed the failed one at once")
	leave()

	// A host that answered is asked again at once.
	g.missed()
	g.wake(nil)
	start = time.Now()
	leave = g.Enter(context.Background())
	require.NotNil(t, leave)
	assert.Less(t, time.Since(start), pace/2)
	leave()

	// A link that is stopped while it waits gives its turn back.
	g.missed()
	ctx, cancel := context.WithTimeout(context.Background(), pace/10)
	defer cancel()
	assert.Nil(t, g.Enter(ctx))
	leave = g.Enter(context.Background())
	require.NotNil(t, leave, "the turn of the link that left was lost")
	leave()
}

func TestAGateWithNoPaceWaitsForNothing(t *testing.T) {
	g := NewGate()
	g.missed()
	start := time.Now()
	leave := g.Enter(context.Background())
	require.NotNil(t, leave)
	assert.Less(t, time.Since(start), 100*time.Millisecond)
	leave()
}
