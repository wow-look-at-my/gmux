// jobs.go holds Jobs: what the local panes run in their foregrounds.

package mux

import "github.com/wow-look-at-my/go-tmux/pty"

// job is the arguments of the job in the foreground of the terminal. A shell
// at its prompt has none.
func (b *localBackend) job() []string {
	pgrp, err := b.pty.Foreground()
	if err != nil || pgrp == b.pty.Pid() {
		return nil
	}
	args, _ := pty.Args(pgrp)
	return args
}

// Jobs is the arguments of the job each local pane runs in its foreground. It reads them with no lock of the
// multiplexer held.
func (m *Mux) Jobs() [][]string {
	m.mu.Lock()
	var local []*localBackend
	for _, s := range m.sessions {
		for _, w := range s.windows {
			for _, p := range w.panes {
				if b, ok := p.backend.(*localBackend); ok {
					local = append(local, b)
				}
			}
		}
	}
	m.mu.Unlock()
	var jobs [][]string
	for _, b := range local {
		if args := b.job(); len(args) > 0 {
			jobs = append(jobs, args)
		}
	}
	return jobs
}
