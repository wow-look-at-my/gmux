// attach.go holds the server's half of an attached client: a program drawn on the terminal the client handed over.

package server

import (
	"errors"
	"net"
	"os"
	"strings"

	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/ui"
	"github.com/wow-look-at-my/tml"
)

// attach runs a client's program until it detaches, its session ends, or its terminal goes away.
func (s *Server) attach(conn *net.UnixConn, reader *Reader, req Request, files []*os.File) {
	fail := func(err error) { _ = WriteMessage(conn, Response{Error: err.Error()}) }
	if len(files) < 2 {
		fail(errors.New("an attach hands over the terminal's input and output"))
		return
	}
	// What the terminal can show is the client's to say, and a new session's first program starts with it.
	s.mux.SetTerminal(req.Env)
	measure := func() {
		if width, height, ok := pty.CellSize(files[1]); ok {
			s.mux.SetCellSize(width, height)
		}
	}
	measure()
	session, err := s.sessionFor(req)
	if err != nil {
		fail(err)
		return
	}
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	s.mu.Unlock()

	options := ui.Options{
		Mux: s.mux, Session: session, ID: id, Light: req.Light, FixedTheme: req.FixedTheme, Hosts: s.hosts,
		Pictures: mux.ShowsPictures(req.Env),
		// The client's own program ends with the server, so the end runs apart from it.
		StopServer: func(keepRemote bool) {
			go func() {
				s.wind(keepRemote)
				s.Close()
			}()
		},
		Shield: s.shield, Risk: s.risk,
	}
	if s.stats != nil {
		options.Stats = s.stats
	}
	if s.prs != nil {
		options.PRs = s.prs
	}
	client, err := ui.New(options)
	if err != nil {
		fail(err)
		return
	}
	// The terminal is the client's, so what it can show is read from the client's environment.
	programOptions := ui.ProgramOptions()
	programOptions.Input, programOptions.Output, programOptions.Env = files[0], files[1], lookup(req.Env)
	program, err := tml.NewProgram(client.View(), client, programOptions)
	if err != nil {
		fail(err)
		return
	}
	stop := client.Start(program)
	defer stop()

	s.mu.Lock()
	if s.restarting {
		// An upgrade began while this attach got ready. The session crosses, and the client attaches to it there.
		s.mu.Unlock()
		_ = WriteMessage(conn, Response{Session: session.Name, Exit: ExitRestart})
		return
	}
	s.attached[id] = &attachment{program: program, client: client}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.attached, id)
		s.mu.Unlock()
	}()

	go func() {
		// Every line after the request says the terminal changed size.
		for {
			var msg Request
			if err := reader.Read(&msg); err != nil {
				client.Close(program, ui.Detached)
				return
			}
			// A new size, or a new font, is a new size of a cell.
			measure()
			client.Wake(program)
		}
	}()

	s.mux.Touch(session)
	runErr := program.Run()
	// The client may show another session than the one it attached to, and that one may be gone.
	resp := Response{Session: client.Session().Name, Exit: exitName(client.Outcome())}
	if runErr != nil && !errors.Is(runErr, tml.ErrInterrupted) {
		resp.Error = runErr.Error()
	}
	_ = WriteMessage(conn, resp)
}

// sessionFor finds the session an attach names, or creates the one it asks for.
func (s *Server) sessionFor(req Request) (*mux.Session, error) {
	if req.Create {
		return s.create(req)
	}
	if req.Host != "" {
		// An attach to a session of another host shows that tmux session as it is.
		session, err := s.hosts.Mirror(s.mux, req.Host, req.Target)
		if err == nil {
			s.mu.Lock()
			s.hadWork = true
			s.mu.Unlock()
		}
		return session, err
	}
	return s.mux.Find(req.Target)
}

func exitName(outcome ui.Outcome) string {
	switch outcome {
	case ui.SessionEnded:
		return ExitExited
	case ui.ServerClosed:
		return ExitClosed
	case ui.ServerRestarts:
		return ExitRestart
	}
	return ExitDetached
}

// lookup reads a variable from an environment given as a list.
func lookup(env []string) func(string) string {
	return func(name string) string {
		// The last entry of a name stands, as it does for a program started with the environment.
		found := ""
		for _, entry := range env {
			if value, ok := strings.CutPrefix(entry, name+"="); ok {
				found = value
			}
		}
		return found
	}
}
