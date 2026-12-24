// follow.go shows the sessions of each host the user has a connection to, with nobody asking.

package server

import (
	"sort"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/hosts"
)

// followEvery is how often the server looks at each host it follows.
const followEvery = 5 * time.Second

// following is the looks at hosts that have no answer yet.
type following struct {
	mu   sync.Mutex
	busy set.Set[string]
}

// follow looks at the followed hosts at a fixed interval, until the server closes.
func (s *Server) follow(every time.Duration) {
	if every <= 0 {
		every = followEvery
	}
	f := &following{busy: set.New[string]()}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		s.followOnce(f)
		select {
		case <-s.done:
			return
		case <-ticker.C:
		}
	}
}

// followed names the hosts to follow: each host with a link that is up. Each host an ssh command in the
// foreground of a local pane reaches.
func (s *Server) followed() []string {
	names := set.New[string]()
	for _, name := range s.hosts.Up() {
		names.Add(name)
	}
	for _, args := range s.mux.Jobs() {
		if h, ok := hosts.FromSSH(args); ok && s.hosts.Note(h) {
			names.Add(h.Name)
		}
	}
	out := names.Values()
	sort.Strings(out)
	return out
}

// followOnce starts a look at each followed host that has none running. A look waits for its host, so each runs
// apart. A host that gives no answer is asked again at the next interval.
func (s *Server) followOnce(f *following) {
	names := s.followed()
	// A host whose link dropped and tries again keeps what it had: a view the user closed stays closed.
	s.hosts.Followed(append(s.hosts.Linked(), names...))
	for _, name := range names {
		f.mu.Lock()
		fresh := f.busy.Add(name)
		f.mu.Unlock()
		if !fresh {
			continue
		}
		go func() {
			defer func() {
				f.mu.Lock()
				f.busy.Remove(name)
				f.mu.Unlock()
			}()
			made, err := s.hosts.Follow(s.mux, name)
			if err != nil {
				s.opts.Logf("follow %s: %v", name, err)
			}
			for _, session := range made {
				if info, ok := s.mux.Info(session); ok {
					s.opts.Logf("follow %s: showing its session %s", name, info.Target)
				}
			}
		}()
	}
}
