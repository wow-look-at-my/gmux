package hosts

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// wideLines is how many lines wideFlood prints.
const wideLines = 10000

// wideFlood prints numbered lines over a few seconds. The lines are wide. They fill the pipe to this server many
// times over, and tmux has to hold what a reader that stands still does not take.
var wideFlood = fmt.Sprintf(
	`sleep 0.5; pad=$(printf '%%090d' 0); i=0; while [ $i -lt %d ]; do echo "L$i $pad"; i=$((i+1)); `+
		`[ $((i %% 700)) -eq 0 ] && sleep 0.3; done; exec sleep 600`, wideLines)

func TestAPaneTmuxPausedComesBackWithEveryLine(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		var mu sync.Mutex
		var logged []string
		manager := New(Options{
			Registry: func() (Registry, error) {
				return Registry{Hosts: []Host{{Name: "t", Kind: "local", Tmux: srv.Tmux()}}}, nil
			},
			Owner: "one", Scrollback: 2 * wideLines, PauseAfter: time.Second,
			Logf: func(format string, args ...any) {
				mu.Lock()
				defer mu.Unlock()
				logged = append(logged, fmt.Sprintf(format, args...))
			},
		})
		t.Cleanup(func() { manager.Shutdown(time.Second) })
		m := mux.New(mux.Config{Shell: "/bin/sh", Scrollback: 2 * wideLines, Hosts: manager})
		t.Cleanup(m.Close)
		s, err := m.NewSession(mux.SessionOptions{
			Cols: 120, Rows: 20, Spawn: mux.Spawn{Host: "t", Command: []string{"sh", "-c", wideFlood}},
		})
		require.NoError(t, err)
		p := m.ActivePane(s)

		// The reader stands still at the first output, so tmux holds what follows, and that grows old.
		first, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		var slowUntil atomic.Int64
		stop := p.Tap(func([]byte) {
			once.Do(func() {
				close(first)
				<-release
				slowUntil.Store(time.Now().Add(5 * time.Second).UnixNano())
			})
			if time.Now().UnixNano() < slowUntil.Load() {
				time.Sleep(time.Millisecond)
			}
		})
		let := sync.OnceFunc(func() { close(release) })
		// A failed wait lets the reader go first, and only then takes the tap away: the tap holds the pane's lock.
		defer stop()
		defer let()
		select {
		case <-first:
		case <-time.After(wait):
			t.Fatal("the program printed nothing")
		}
		// An old tmux pauses no pane. It keeps what the reader does not take, and the reader gets every line late.
		version, err := srv.Run("-V")
		require.NoError(t, err)
		pauses := tmuxctl.Pauses(strings.TrimPrefix(strings.TrimSpace(version), "tmux "))
		if pauses {
			// Alone, this server only holds the program back: tmux stops reading a pane all of whose clients are full.
			srv.Watch(keeperOf(t, srv, "one"))
		}
		time.Sleep(2500 * time.Millisecond)
		let()

		want := make([]string, wideLines)
		for i := range want {
			want[i] = fmt.Sprintf("L%d %s", i, strings.Repeat("0", 90))
		}
		require.Eventually(t, func() bool { return slices.Equal(lines(p), want) }, 3*wait, 5*tick,
			"the pane holds every line once")
		if !pauses {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		assert.True(t, slices.ContainsFunc(logged, func(line string) bool { return strings.Contains(line, "tmux paused the pane") }),
			"tmux paused the pane on its own, and a resync answered it; the log holds:\n%s", strings.Join(logged, "\n"))
	})
}
