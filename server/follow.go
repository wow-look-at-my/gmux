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

// missedLooks is how many intervals pass after a look with no answer, before the next look at a host with no link.
const missedLooks = 12

// following is the looks at hosts that have no answer yet.
type following struct {
	mu   sync.Mutex
	busy set.Set[string]
	// wait counts down the intervals each host is left alone.
	wait map[string]int
}

// begin reports whether a look at a host starts now. up is set for a host with a link: a look there rides it.
func (f *following) begin(name string, up bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !up && f.wait[name] > 0 {
		f.wait[name]--
		return false
	}
	return f.busy.Add(name)
}

// end records a look that is over, and whether the host answered.
func (f *following) end(name string, answered bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.busy.Remove(name)
	delete(f.wait, name)
	if !answered {
		f.wait[name] = missedLooks - 1
	}
}

// follow looks at the followed hosts at a fixed interval, until the server closes.
func (s *Server) follow(every time.Duration) {
	if every <= 0 {
		every = followEvery
	}
	f := &following{busy: set.New[string](), wait: map[string]int{}}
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
// apart. A host with a link that gives no answer is asked again at the next interval.
func (s *Server) followOnce(f *following) {
	names := s.followed()
	// A host whose link dropped and tries again keeps what it had: a view the user closed stays closed.
	s.hosts.Followed(append(s.hosts.Linked(), names...))
	up := set.Of(s.hosts.Up()...)
	for _, name := range names {
		if !f.begin(name, up.Contains(name)) {
			continue
		}
		go func() {
			made, err := s.hosts.Follow(s.mux, name)
			f.end(name, err == nil)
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
