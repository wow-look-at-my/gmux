package prs

import _ "embed"

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

// checkout writes the files of a git checkout by hand. No git runs.
func checkout(t *testing.T, top, branch, address string) {
	t.Helper()
	write(t, filepath.Join(top, ".git", "HEAD"), "ref: refs/heads/"+branch+"\n")
	write(t, filepath.Join(top, ".git", "config"), "[core]\n\tbare = false\n; a note\n[remote \"origin\"]\n\turl = "+
		address+"\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n[remote \"fork\"]\n\turl = https://github.com/me/app\n"+
		"[branch \"mine\"]\n\tremote = fork\n\tmerge = refs/heads/mine\n")
}

func TestFindReadsTheBranchAndTheRepositoryOfACheckout(t *testing.T) {
	top := t.TempDir()
	checkout(t, top, "feature/x", "git@github.com:acme/app.git")
	deep := filepath.Join(top, "a", "b")
	require.NoError(t, os.MkdirAll(deep, 0o700))
	found, ok := Find(deep)
	require.True(t, ok)
	assert.Equal(t, Checkout{Repo: "acme/app", Branch: "feature/x"}, found, "a directory inside a checkout is in it")

	// A worktree has its own branch, and the remotes of the checkout it came from.
	tree := t.TempDir()
	own := filepath.Join(top, ".git", "worktrees", "side")
	write(t, filepath.Join(tree, ".git"), "gitdir: "+own+"\n")
	write(t, filepath.Join(own, "HEAD"), "ref: refs/heads/side\n")
	write(t, filepath.Join(own, "commondir"), "../..\n")
	found, ok = Find(tree)
	require.True(t, ok)
	assert.Equal(t, Checkout{Repo: "acme/app", Branch: "side"}, found)

	// A branch that follows another remote is a branch of that repository.
	write(t, filepath.Join(top, ".git", "HEAD"), "ref: refs/heads/mine\n")
	found, ok = Find(top)
	require.True(t, ok)
	assert.Equal(t, Checkout{Repo: "me/app", Branch: "mine"}, found)

	write(t, filepath.Join(top, ".git", "HEAD"), "0123456789abcdef0123456789abcdef01234567\n")
	_, ok = Find(top)
	assert.False(t, ok, "a checkout on no branch has no pull request")

	elsewhere := t.TempDir()
	checkout(t, elsewhere, "main", "git@gitlab.com:acme/app.git")
	_, ok = Find(elsewhere)
	assert.False(t, ok, "a remote on another host is not asked about")
	for _, dir := range []string{"", "relative/path", t.TempDir()} {
		_, ok = Find(dir)
		assert.False(t, ok, "%q is in no checkout", dir)
	}
}

func TestSlugReadsTheAddressesGitWrites(t *testing.T) {
	for address, want := range map[string]string{
		"git@github.com:acme/app.git":           "acme/app",
		"git@github.com:acme/app":               "acme/app",
		"ssh://git@github.com/acme/app.git":     "acme/app",
		"https://github.com/acme/app.git":       "acme/app",
		"https://user@github.com/acme/app/":     "acme/app",
		"git://github.com/acme/app":             "acme/app",
		"https://notgithub.com/acme/app":        "",
		"https://github.com.evil.io/acme/app":   "",
		"https://github.com/acme":               "",
		"https://github.com/acme/app/tree/main": "",
		"/srv/git/app.git":                      "",
		"":                                      "",
	} {
		got, ok := slug(address)
		assert.Equal(t, want, got, address)
		assert.Equal(t, want != "", ok, address)
	}
}

// reply is an answer of GitHub.
//
//go:embed testdata/reply.json
var reply string

func TestAnAnswerIsReadIntoThePullRequestOfEachCheckout(t *testing.T) {
	wanted := []Checkout{{"acme/app", "feat"}, {"me/lib", "fix"}, {"acme/none", "main"}, {"gone/repo", "main"}}
	query, vars := question(wanted)
	assert.Contains(t, query, "r3: repository(owner: $o3, name: $n3)")
	assert.Contains(t, query, "pullRequests(headRefName: $b1, first: 5")
	assert.Equal(t, "acme", vars["o0"])
	assert.Equal(t, "app", vars["n0"])
	assert.Equal(t, "fix", vars["b1"])
	assert.Len(t, vars, 12)

	found, ok := answer([]byte(reply), wanted)
	require.True(t, ok)
	assert.Equal(t, map[Checkout]PR{
		wanted[0]: {
			Number: 12, Title: "Add the thing", URL: "https://github.com/acme/app/pull/12", State: Open, Draft: true,
			Checks: Passed, Review: "approved",
		},
		wanted[1]: {
			Number: 7, Title: "From a fork", URL: "https://github.com/up/lib/pull/7", State: Merged, Checks: Failed,
			Review: "changes",
		},
	}, found, "an open pull request of the branch comes before an older one, and a fork's branch of the same name is another")

	for _, bad := range []string{"", "not json", `{"message": "Bad credentials"}`, `{"data": null}`} {
		_, ok = answer([]byte(bad), wanted)
		assert.False(t, ok, bad)
	}
}

func TestATrackerAsksOneQuestionAndKeepsTheAnswer(t *testing.T) {
	var clock atomic.Int64
	clock.Store(time.Date(2026, 3, 4, 15, 0, 0, 0, time.UTC).UnixNano())
	pass := func(d time.Duration) { clock.Add(int64(d)) }
	var mu sync.Mutex
	var asked []map[string]string
	fail := false
	asks := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(asked)
	}
	var said []string
	tracker := New(Options{
		Now: func() time.Time { return time.Unix(0, clock.Load()) },
		Ask: func(_ context.Context, _ string, vars map[string]string) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			asked = append(asked, vars)
			if fail {
				return nil, errors.New("no route to GitHub")
			}
			return []byte(reply), nil
		},
		Logf: func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			said = append(said, format)
		},
	})
	t.Cleanup(tracker.Close)

	app, lib := t.TempDir(), t.TempDir()
	checkout(t, app, "feat", "git@github.com:acme/app.git")
	checkout(t, lib, "fix", "https://github.com/me/lib.git")
	dirs := []string{app, lib, filepath.Join(app, "."), t.TempDir()}
	_, ok := tracker.For(app)
	assert.False(t, ok, "nothing is known of a directory nobody watched")

	settled := func(want int) {
		t.Helper()
		require.Eventually(t, func() bool {
			tracker.mu.Lock()
			defer tracker.mu.Unlock()
			return !tracker.asking && asks() == want
		}, 10*time.Second, time.Millisecond)
	}
	tracker.Watch(dirs)
	settled(1)
	assert.Len(t, asked[0], 6, "one question asks about each checkout one time")
	pr, ok := tracker.For(app)
	require.True(t, ok)
	assert.Equal(t, 12, pr.Number)
	pr, ok = tracker.For(lib)
	require.True(t, ok)
	assert.Equal(t, Merged, pr.State)

	// An answer stands for a while: no look and no question comes sooner than its time.
	tracker.Watch(dirs)
	pass(lookEvery)
	tracker.Watch(dirs)
	settled(1)
	pass(freshFor)
	tracker.Watch(dirs)
	settled(2)

	// GitHub out of reach: what is known stays while it is not too old, and the log says why one time.
	fail = true
	pass(freshFor)
	tracker.Watch(dirs)
	settled(3)
	pass(freshFor)
	tracker.Watch(dirs)
	settled(4)
	_, ok = tracker.For(app)
	assert.True(t, ok)
	assert.Len(t, said, 1)
	pass(staleAfter)
	_, ok = tracker.For(app)
	assert.False(t, ok, "an answer that is too old is not shown as the state of anything")
}
