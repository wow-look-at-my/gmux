// oom.go holds what Linux's out-of-memory killer is told. The server asks to be passed over, and each program of a
// pane is offered first. A system with no such file, a Mac, is told nothing.

package pty

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

const (
	// oomFloor is the score of a process the killer never takes.
	oomFloor = -1000
	// oomCeiling is the highest score.
	oomCeiling = 1000
	// oomOffer is how far above the server a program of a pane stands.
	oomOffer = 300
)

// oomPath is the file that holds the score of a process.
func oomPath(pid string) string { return "/proc/" + pid + "/oom_score_adj" }

// oomScore reads the score of a process. ok is false where the system keeps none.
func oomScore(pid string) (score int, ok bool) {
	data, err := os.ReadFile(oomPath(pid))
	if err != nil {
		return 0, false
	}
	score, err = strconv.Atoi(strings.TrimSpace(string(data)))
	return score, err == nil
}

// Floor is the score of a process the killer never takes.
const Floor = oomFloor

// Score is the score of this process. shielded is true when the killer never takes it. ok is false where the
// system keeps no score.
func Score() (score int, shielded, ok bool) {
	score, ok = oomScore("self")
	return score, ok && score == oomFloor, ok
}

// ScoreFile is the file that holds the score of a process.
func ScoreFile(pid int) string { return oomPath(strconv.Itoa(pid)) }

// Shield asks the killer to pass this process over.
func Shield() (score int, shielded, ok bool) {
	now, ok := oomScore("self")
	if !ok {
		return 0, false, false
	}
	score = lowest(now, setScore)
	return score, score == oomFloor, true
}

// lowest sets the lowest score the system allows below now, and returns the
// score that stands.
func lowest(now int, set func(score int) error) int {
	for _, score := range []int{oomFloor, 0} {
		if score < now && set(score) == nil {
			return score
		}
	}
	return now
}

// oomOrdinary is the score of a program nobody said anything about.
const oomOrdinary = 0

// offered is the score of a program of a pane, from the score of this
// process.
func offered(server int) int {
	if server == oomFloor {
		return oomOrdinary
	}
	return min(oomCeiling, max(server, 0)+oomOffer)
}

// plain is the score of a program of the server that is no program of a pane:
// the score of the server. Never the one the killer passes over.
func plain(server int) int {
	if server == oomFloor {
		return oomOrdinary
	}
	return server
}

// Begin starts a program of the server that is no program of a pane.
func Begin(cmd *exec.Cmd) error {
	own := offer(plain)
	defer own()
	return cmd.Start()
}

// Run is Begin, and waits for the program.
func Run(cmd *exec.Cmd) error {
	if err := Begin(cmd); err != nil {
		return err
	}
	return cmd.Wait()
}

// Output runs a program as Run does, and returns what it wrote to its standard output.
func Output(cmd *exec.Cmd) ([]byte, error) {
	var out, said bytes.Buffer
	cmd.Stdout = &out
	keep := cmd.Stderr == nil
	if keep {
		cmd.Stderr = &said
	}
	err := Run(cmd)
	// A program that failed says why on its standard error, and the error carries that.
	var failed *exec.ExitError
	if keep && errors.As(err, &failed) {
		failed.Stderr = said.Bytes()
	}
	return out.Bytes(), err
}

// Combined is Output with the standard error in it too.
func Combined(cmd *exec.Cmd) ([]byte, error) {
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := Run(cmd)
	return out.Bytes(), err
}

// Ease gives the ordinary score to each of the processes that still has the score a server at the given score
// offered its panes. A server that the killer now passes over calls it for the programs it started before.
func Ease(pids []int, server int) {
	was := min(oomCeiling, max(server, 0)+oomOffer)
	for _, pid := range pids {
		id := strconv.Itoa(pid)
		if score, ok := oomScore(id); ok && score == was {
			_ = os.WriteFile(oomPath(id), []byte(strconv.Itoa(oomOrdinary)), 0)
		}
	}
}

// oomMu lets one program start at a time while this process holds the score of a pane.
var oomMu sync.Mutex

// offer gives this process the score of a program of a pane, for the program it starts next. A program takes the score of its parent, and so does all that it starts. The function it returns puts the own score back. A score that
// something else set meanwhile, such as root, stays.
func offer(score func(server int) int) (own func()) {
	oomMu.Lock()
	server, ok := oomScore("self")
	raised := score(server)
	if !ok || raised == server || setScore(raised) != nil {
		return oomMu.Unlock
	}
	return func() {
		defer oomMu.Unlock()
		if now, ok := oomScore("self"); ok && now == raised {
			_ = setScore(server)
		}
	}
}

// setScore sets the score of this process.
func setScore(score int) error {
	return os.WriteFile(oomPath("self"), []byte(strconv.Itoa(score)), 0)
}
