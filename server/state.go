// state.go holds the file a server keeps its sessions in, so that the next server on the socket takes back their
// programs. This holds on other hosts.

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// saveDelay is how long after a change the state is written: a burst of changes writes it once.
const saveDelay = 500 * time.Millisecond

// savedState is what the file holds: the sessions, and the programs to end at the next connect to their host.
type savedState struct {
	mux.State
	Kills map[string][]string `json:"kills,omitempty"`
}

// StatePath is the file the server of a socket keeps its sessions in.
func StatePath(socket string) string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.TempDir()
		}
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "gmux", hosts.Owner(socket)+".json")
}

// restore makes the sessions the last server on the socket saved. A file it cannot read is moved aside and named in
// the log, so that the next save does not write over it.
func (s *Server) restore() {
	path := s.opts.StateFile
	var state savedState
	if s.handed != nil {
		// The server before this handed its sessions over whole, with the programs of this machine.
		state, path = savedState{State: s.handed.State, Kills: s.handed.Kills}, "the server before this one"
		s.handed = nil
	} else {
		if path == "" {
			return
		}
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err == nil {
			err = json.Unmarshal(data, &state)
		}
		if err != nil {
			aside := path + ".unreadable"
			_ = os.Rename(path, aside)
			s.opts.Logf("error: cannot read the saved sessions, moved to %s: %v", aside, err)
			return
		}
	}
	s.hosts.Hold()
	defer s.hosts.Resume()
	for host, keys := range state.Kills {
		for _, key := range keys {
			if err := s.hosts.KillLater(host, key); err != nil {
				s.opts.Logf("error: cannot end %s on %s: %v", key, host, err)
			}
		}
	}
	n, err := s.mux.Restore(state.State, os.Environ())
	if err != nil {
		s.opts.Logf("error: not every saved pane came back: %v", err)
	}
	for _, saved := range state.Mirrors {
		session, err := s.hosts.Mirror(s.mux, saved.Host, saved.Target)
		if err != nil {
			s.opts.Logf("error: cannot show %s of %s again: %v", saved.Target, saved.Host, err)
			continue
		}
		n++
		if session.Name != saved.Name {
			// The name it had comes back when no session took it meanwhile.
			_ = s.mux.RenameSession(session, saved.Name)
		}
	}
	if n > 0 {
		s.mu.Lock()
		s.hadWork = true
		s.mu.Unlock()
	}
	s.opts.Logf("restored %d sessions from %s", n, path)
}

// adoptOrphans makes a session for the programs of this server on a host that no pane holds.
func (s *Server) adoptOrphans(host string, orphans []mux.Orphan) {
	session, err := s.mux.AdoptOrphans(host, orphans, os.Environ())
	if err != nil {
		s.opts.Logf("error: not every program on %s came back: %v", host, err)
	}
	if session == nil {
		return
	}
	s.mu.Lock()
	s.hadWork = true
	s.mu.Unlock()
	s.opts.Logf("took back %d programs on %s into session %s", len(orphans), host, session.Name)
}

// saveSoon writes the state a moment from now. It never blocks, so a watcher of the multiplexer may call it.
func (s *Server) saveSoon() {
	if s.opts.StateFile == "" {
		return
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if s.saveTimer != nil || s.frozen {
		return
	}
	s.saveTimer = time.AfterFunc(saveDelay, func() {
		s.saveMu.Lock()
		s.saveTimer = nil
		frozen := s.frozen
		s.saveMu.Unlock()
		if !frozen {
			s.save()
		}
	})
}

// freeze stops the saves that changes ask for: the server is closing, and writes its last state itself.
func (s *Server) freeze() {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.frozen = true
	if s.saveTimer != nil {
		s.saveTimer.Stop()
		s.saveTimer = nil
	}
}

// save writes the state now. A state with nothing in it removes the file.
func (s *Server) save() {
	path := s.opts.StateFile
	if path == "" {
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	state := savedState{State: s.mux.Save(), Kills: s.hosts.PendingKills()}
	if len(state.Sessions) == 0 && len(state.Mirrors) == 0 && len(state.Kills) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.opts.Logf("error: cannot remove %s: %v", path, err)
		}
		return
	}
	if err := writeAtomic(path, state); err != nil {
		s.opts.Logf("error: cannot save the sessions: %v", err)
	}
}

// writeAtomic writes a value as JSON to a file that a reader sees whole or not at all.
func writeAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "\t")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	return nil
}
