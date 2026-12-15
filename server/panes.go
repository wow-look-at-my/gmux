// panes.go holds what a script asks about panes: the listing, and the wait for a bell.

package server

import (
	"fmt"
	"time"

	"github.com/wow-look-at-my/go-tmux/mux"
)

// PaneLine is one pane in a listing.
type PaneLine struct {
	// ID names the pane in a target, as %ID.
	ID         int    `json:"id"`
	Session    string `json:"session"`
	Window     int    `json:"window"`
	WindowName string `json:"windowName"`
	// Active is set on the pane a command acts on when its target names only the session.
	Active   bool   `json:"active"`
	Floating bool   `json:"floating,omitempty"`
	Command  string `json:"command"`
	Dir      string `json:"dir"`
	Title    string `json:"title"`
	Cols     int    `json:"cols"`
	Rows     int    `json:"rows"`
	// History is the lines of text above the screen that a capture can add.
	History int `json:"history"`
	// Pid is the process the pane started. It is zero for a program on another host.
	Pid  int    `json:"pid,omitempty"`
	Host string `json:"host,omitempty"`
	// Bells counts the bells of the program. Bell and Activity are the marks nobody looked at yet.
	Bells    int  `json:"bells"`
	Bell     bool `json:"bell"`
	Activity bool `json:"activity"`
	// Status is what the program says it does: idle, working, waiting or asking. Note is what it waits for.
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
	// PR is the pull request of the branch the pane's directory has checked out, where GitHub has one.
	PR *PullLine `json:"pr,omitempty"`
}

// PullLine is a pull request in a listing.
type PullLine struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	// State is open, merged or closed. Checks is passed, failed or running, and Review approved, changes or required.
	State  string `json:"state"`
	Draft  bool   `json:"draft,omitempty"`
	Checks string `json:"checks,omitempty"`
	Review string `json:"review,omitempty"`
}

// watchPRs names the checkouts whose pull requests are wanted. The bars want them while a client looks, and a
// listing wants them when it is asked for.
func (s *Server) watchPRs(asked bool) {
	if s.prs == nil {
		return
	}
	s.mu.Lock()
	looking := len(s.attached) > 0
	s.mu.Unlock()
	if asked || looking {
		s.prs.Watch(s.mux.LocalDirs())
	}
}

// pull is the pull request of a pane of this machine, for a listing.
func (s *Server) pull(p mux.PaneLine) *PullLine {
	if s.prs == nil || p.Host != "" {
		return nil
	}
	pr, ok := s.prs.For(p.Dir)
	if !ok {
		return nil
	}
	return &PullLine{
		Number: pr.Number, Title: pr.Title, URL: pr.URL, State: pr.State, Draft: pr.Draft, Checks: pr.Checks, Review: pr.Review,
	}
}

// panes lists the panes of the session a target names, or of every session for no target.
func (s *Server) panes(target string) (Response, error) {
	name := ""
	if target != "" {
		session, err := s.mux.Find(target)
		if err != nil {
			return Response{}, err
		}
		name = session.Name
	}
	var resp Response
	list := s.mux.PaneList()
	s.watchPRs(true)
	for _, p := range list {
		if name != "" && p.Session != name {
			continue
		}
		resp.Panes = append(resp.Panes, PaneLine{
			ID: p.ID, Session: p.Session, Window: p.Window, WindowName: p.WindowName, Active: p.Active,
			Floating: p.Floating, Command: p.Command, Dir: p.Dir, Title: p.Title, Cols: p.Cols, Rows: p.Rows,
			History: p.History, Pid: p.Pid, Host: p.Host, Bells: p.Bells, Bell: p.Bell, Activity: p.Activity,
			Status: p.Status.String(), Note: p.Note, PR: s.pull(p),
		})
	}
	return resp, nil
}

// wait answers with the first bell, notification or program that comes to wait after the request, from a session
// the request names. gone is closed when the client goes away.
func (s *Server) wait(req Request, gone <-chan struct{}) (Response, error) {
	var sessions []*mux.Session
	for _, target := range req.Targets {
		session, err := s.mux.Find(target)
		if err != nil {
			return Response{}, err
		}
		sessions = append(sessions, session)
	}
	// A watcher must not block. One event is enough, so the rest are dropped.
	events := make(chan mux.Event, 1)
	stop := s.mux.Watch(func(event mux.Event) {
		if event.Kind != mux.Bell && event.Kind != mux.Notify && event.Kind != mux.Waits {
			return
		}
		if len(sessions) > 0 && !contains(sessions, event.Session) {
			return
		}
		select {
		case events <- event:
		default:
		}
	})
	defer stop()

	var timeout <-chan time.Time
	if req.Timeout > 0 {
		timer := time.NewTimer(time.Duration(req.Timeout) * time.Millisecond)
		defer timer.Stop()
		timeout = timer.C
	}
	select {
	case event := <-events:
		resp := Response{Event: "bell", Pane: event.Pane.ID}
		if event.Kind == mux.Waits {
			// The event is the status the program came to: waiting or asking.
			resp.Event, resp.Output = event.Title, event.Text
		}
		if event.Kind == mux.Notify {
			resp.Event, resp.Output = "notify", event.Text
			if event.Title != "" {
				resp.Output = event.Title + ": " + event.Text
			}
		}
		if info, ok := s.mux.Info(event.Session); ok {
			resp.Session = info.Name
		}
		return resp, nil
	case <-timeout:
		return Response{}, fmt.Errorf("no bell in %s", time.Duration(req.Timeout)*time.Millisecond)
	case <-gone:
		return Response{}, nil
	case <-s.done:
		return Response{}, fmt.Errorf("the server ended")
	}
}

func contains(sessions []*mux.Session, session *mux.Session) bool {
	for _, s := range sessions {
		if s == session {
			return true
		}
	}
	return false
}
