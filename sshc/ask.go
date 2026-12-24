// ask.go asks the user what a sign-in needs: passwords, the questions of a host, and a yes.

package sshc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/wow-look-at-my/go-tmux/pty"
)

// askpass is the program that asks in place of the terminal, or empty. The environment says so, as it does for ssh.
func askpass() string {
	how := strings.ToLower(os.Getenv("SSH_ASKPASS_REQUIRE"))
	display := os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
	if how != "force" && !(how == "prefer" && display) {
		return ""
	}
	return cmp.Or(os.Getenv("SSH_ASKPASS"), "/usr/X11R6/bin/ssh-askpass")
}

// ask asks one question. The answer to a hidden one does not show.
func (s *signIn) ask(ctx context.Context, prompt string, hidden bool) (string, error) {
	if s.o.Console == nil {
		return "", errors.New("nobody is here to answer")
	}
	program := askpass()
	if program == "" {
		return s.o.Console.Ask(ctx, prompt, hidden)
	}
	cmd := exec.CommandContext(ctx, program, prompt)
	cmd.Stderr = s.o.Console
	out, err := pty.Output(cmd)
	if err != nil {
		return "", fmt.Errorf("%s: %w", program, err)
	}
	answer, _, _ := strings.Cut(strings.ReplaceAll(string(out), "\r", "\n"), "\n")
	return answer, nil
}

// who is the user and the host as a question names them.
func (s *signIn) who() string { return s.conf.User + "@" + s.conf.Name }

func (s *signIn) password() (string, error) {
	if s.words++; s.words > 1 {
		s.tell("Permission denied, please try again.\n")
	}
	return s.ask(s.ctx, s.who()+"'s password: ", true)
}

// newPassword answers a host that says the password is too old.
func (s *signIn) newPassword(prompt, _ string) (old, fresh string, err error) {
	if prompt != "" {
		s.tell("%s\n", strings.TrimRight(prompt, "\r\n"))
	}
	if old, err = s.ask(s.ctx, "Enter "+s.who()+"'s old password: ", true); err != nil {
		return "", "", err
	}
	for {
		if fresh, err = s.ask(s.ctx, "Enter "+s.who()+"'s new password: ", true); err != nil {
			return "", "", err
		}
		again, err := s.ask(s.ctx, "Retype "+s.who()+"'s new password: ", true)
		if err != nil {
			return "", "", err
		}
		if again == fresh {
			return old, fresh, nil
		}
		s.tell("Mismatch; try again.\n")
	}
}

// challenge asks the questions of the host.
func (s *signIn) challenge(name, instruction string, questions []string, echos []bool) ([]string, error) {
	for _, text := range []string{name, instruction} {
		if text != "" {
			s.tell("%s\n", strings.TrimRight(text, "\r\n"))
		}
	}
	answers := make([]string, len(questions))
	for i, question := range questions {
		answer, err := s.ask(s.ctx, fmt.Sprintf("(%s) %s", s.who(), question), !echos[i])
		if err != nil {
			return nil, err
		}
		answers[i] = answer
	}
	return answers, nil
}
