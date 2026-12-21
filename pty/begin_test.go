package pty

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-containers/set"
)

func TestAPaneOfAServerTheKillerPassesOverIsAnOrdinaryProgram(t *testing.T) {
	assert.Equal(t, 0, offered(-1000), "a server that is never taken needs no program before it")
	assert.Equal(t, 300, offered(0), "any other server offers its panes first")
	assert.Equal(t, 0, plain(-1000), "no program of the server takes the score that is never taken")
	assert.Equal(t, 0, plain(0))
	assert.Equal(t, 200, plain(200), "the score of a server that is taken is the score of what it starts")
}

// A program that is no program of a pane has the score of the server. Its output comes back as from a plain start.
func TestAProgramOfTheServerStartsWithThePlainScore(t *testing.T) {
	out, err := Output(exec.Command("/bin/sh", "-c", "cat /proc/self/oom_score_adj 2>/dev/null; echo done"))
	require.NoError(t, err)
	if server, ok := oomScore("self"); ok {
		assert.Equal(t, strconv.Itoa(plain(server))+"\ndone\n", string(out))
	}
	both, err := Combined(exec.Command("/bin/sh", "-c", "echo out; echo err >&2"))
	require.NoError(t, err)
	assert.Equal(t, "out\nerr\n", string(both))

	_, err = Output(exec.Command("/bin/sh", "-c", "echo why >&2; exit 3"))
	var failed *exec.ExitError
	require.ErrorAs(t, err, &failed)
	assert.Equal(t, 3, failed.ExitCode())
	assert.Equal(t, "why\n", string(failed.Stderr), "the error carries what the program said")
	require.Error(t, Run(exec.Command("/nonexistent/program")))
}

func TestEaseGivesTheOrdinaryScoreToAProgramTheServerOfferedFirst(t *testing.T) {
	if _, ok := oomScore("self"); !ok {
		t.Skip("this system keeps no out-of-memory score")
	}
	offeredFirst := exec.Command("/bin/sh", "-c", "echo 300 >/proc/self/oom_score_adj; exec sleep 30")
	own := exec.Command("/bin/sh", "-c", "echo 500 >/proc/self/oom_score_adj; exec sleep 30")
	for _, cmd := range []*exec.Cmd{offeredFirst, own} {
		require.NoError(t, cmd.Start())
		pid := cmd.Process.Pid
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		})
		require.Eventually(t, func() bool {
			score, _ := oomScore(strconv.Itoa(pid))
			return score >= 300
		}, 5*time.Second, 5*time.Millisecond, "the program never set its score")
	}
	Ease([]int{offeredFirst.Process.Pid, own.Process.Pid}, 0)
	first := strconv.Itoa(offeredFirst.Process.Pid)
	score, _ := oomScore(first)
	if score != 0 {
		// A machine that started this test above the ordinary score lets nobody but root go below that.
		require.Error(t, os.WriteFile(oomPath(first), []byte("0"), 0), "Ease left a score it may lower: %d", score)
	}
	score, _ = oomScore(strconv.Itoa(own.Process.Pid))
	assert.Equal(t, 500, score, "a score a program chose for itself stays")
}

// started names the methods that start a program.
var started = set.Of("Start", "Run", "Output", "CombinedOutput")

// A server the killer never takes gives that score to all it starts with a plain start, and to all those start.
// Each package of the server starts its programs through Begin, Run, Output or Combined of this package.
func TestNoPackageOfTheServerStartsAProgramWithAPlainStart(t *testing.T) {
	dirs := []string{"../link", "../hosts", "../prs", "../terminfo", "../server", "../mux", "../stats", "../ui", "../cli", "."}
	for _, dir := range dirs {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		require.NotEmpty(t, files, "no package in %s", dir)
		for _, file := range files {
			// A Mac has no such score. oom.go and pty.go hold the score for their own starts.
			base := filepath.Base(file)
			if strings.HasSuffix(file, "_test.go") || strings.HasSuffix(file, "_macos.go") || base == "oom.go" || base == "pty.go" {
				continue
			}
			where := token.NewFileSet()
			parsed, err := parser.ParseFile(where, file, nil, 0)
			require.NoError(t, err)
			plainStarts(t, where, parsed)
		}
	}
}

// plainStarts fails the test for each plain start in a file. A plain start is a start method on a call of the
// exec package, or on a name that holds such a call.
func plainStarts(t *testing.T, where *token.FileSet, file *ast.File) {
	commands := set.New[string]()
	made := func(e ast.Expr) bool {
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		pkg, isName := sel.X.(*ast.Ident)
		return isName && pkg.Name == "exec" && strings.HasPrefix(sel.Sel.Name, "Command")
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if assign, ok := n.(*ast.AssignStmt); ok && len(assign.Rhs) == 1 && made(assign.Rhs[0]) {
			if name, ok := assign.Lhs[0].(*ast.Ident); ok {
				commands.Add(name.Name)
			}
		}
		return true
	})
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !started.Contains(sel.Sel.Name) {
			return true
		}
		name, isName := sel.X.(*ast.Ident)
		if made(sel.X) || isName && commands.Contains(name.Name) {
			assert.Fail(t, "a plain start of a program", "%s: start it with pty.Begin, pty.Run, pty.Output or pty.Combined",
				where.Position(call.Pos()))
		}
		return true
	})
}
