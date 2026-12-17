// oom.go holds what Linux's out-of-memory killer is told. The server asks to be passed over, and each program of a
// pane is offered first. A system with no such file, a Mac, is told nothing.

package pty

import (
	"os"
	"strconv"
	"strings"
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

// Shield asks the killer to pass this process over. It returns the score the process has after that. shielded is
// true when the killer never takes it. ok is false where the system keeps no score.
func Shield() (score int, shielded, ok bool) {
	now, ok := oomScore("self")
	if !ok {
		return 0, false, false
	}
	score = lowest(now, func(score int) error {
		return os.WriteFile(oomPath("self"), []byte(strconv.Itoa(score)), 0)
	})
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

// offered is the score of a program of a pane, from the score of this process.
func offered(server int) int { return min(oomCeiling, max(server, 0)+oomOffer) }

// offer puts a program this process started ahead of it for the killer. What
// the program starts takes the same score.
func offer(pid int) {
	server, ok := oomScore("self")
	if !ok {
		return
	}
	_ = os.WriteFile(oomPath(strconv.Itoa(pid)), []byte(strconv.Itoa(offered(server))), 0)
}
