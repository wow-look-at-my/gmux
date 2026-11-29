package hosts

import (
	"bytes"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// screens is a sink that counts the whole screens a program's pane is given.
type screens struct {
	mu       sync.Mutex
	output   bytes.Buffer
	replaced int
}

func (s *screens) Output(b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.output.Write(b)
}

func (s *screens) Replace(snap mux.Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replaced++
	s.output.Write(snap.Bytes)
}

func (s *screens) Link(mux.LinkInfo) {}
func (s *screens) Wake()             {}

func (s *screens) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replaced
}

func (s *screens) has(text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Contains(s.output.Bytes(), []byte(text))
}

// A resync pauses the pane itself. tmux reports that pause too, and a tmux that reports it after the answer
// must not start the next resync with it.
func TestAResyncReadsThePaneOnce(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		manager := newManager(t, srv, "one", 0)
		sink := &screens{}
		backend, err := manager.Spawn("t", mux.RemoteSpawn{
			Command: []string{"sh", "-c", "echo ready; exec sleep 600"}, Cols: 60, Rows: 20,
		}, sink)
		require.NoError(t, err)
		t.Cleanup(backend.Close)
		require.Eventually(t, func() bool { return sink.has("ready") }, wait, tick, "the program never printed")

		before := sink.count()
		backend.(*remote).resync()
		require.Eventually(t, func() bool { return sink.count() == before+1 }, wait, tick, "the resync read no screen")
		require.Never(t, func() bool { return sink.count() > before+1 }, time.Second, tick,
			"the pause of a resync started another resync")
	})
}
