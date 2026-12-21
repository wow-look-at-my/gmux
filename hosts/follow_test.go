package hosts

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/internal/tmuxtest"
)

func TestAFollowedHostShowsItsSessionsAsItGetsThem(t *testing.T) {
	tmuxtest.Each(t, func(t *testing.T, bin string) {
		srv := tmuxtest.NewServer(t, bin)
		userSession(t, srv)
		manager := newManager(t, srv, "one", 0)
		m := newMux(t, manager)

		// The first look shows all the host has.
		made, err := manager.Follow(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 1)
		work := made[0]
		info, _ := m.Info(work)
		assert.Equal(t, "work", info.Target)
		assert.Equal(t, []string{"work"}, sessionsOn(srv), "a look makes no session on the host")

		// A later look shows only what the host got since.
		made, err = manager.Follow(m, "t")
		require.NoError(t, err)
		assert.Empty(t, made)
		srv.Must("new-session", "-d", "-s", "late", "cat")
		made, err = manager.Follow(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 1)
		info, _ = m.Info(made[0])
		assert.Equal(t, "late", info.Target)

		// A session the user closed stays closed while the host keeps it.
		m.KillSession(work)
		made, err = manager.Follow(m, "t")
		require.NoError(t, err)
		assert.Empty(t, made, "the closed session did not come back")

		// A host that was not followed for a time shows all it has again.
		manager.Followed(nil)
		made, err = manager.Follow(m, "t")
		require.NoError(t, err)
		require.Len(t, made, 1)
		info, _ = m.Info(made[0])
		assert.Equal(t, "work", info.Target)
	})
}

// recorded makes an ssh that writes its arguments to a file, a line for each call. It returns the command and
// the function that reads the calls back.
func recorded(t *testing.T) ([]string, func() []string) {
	dir := t.TempDir()
	path, log := filepath.Join(dir, "ssh.sh"), filepath.Join(dir, "calls")
	require.NoError(t, os.WriteFile(path, []byte("echo \"$*\" >> "+log+"\nexec ssh \"$@\"\n"), 0o700))
	return []string{"sh", path}, func() []string {
		data, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
}

func TestALookNobodyAskedForUsesNoKeyThatWaitsForATouch(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	userSession(t, srv)
	ssh, calls := recorded(t)
	manager, _ := sshManager(t, srv, sshd.Config(), func(h *Host, _ *Options) { h.SSH = append(ssh, h.SSH[1:]...) })
	m := newMux(t, manager)

	made, err := manager.Follow(m, "t")
	require.NoError(t, err, "a key that needs no touch still signs in")
	require.Len(t, made, 1)
	var look string
	for _, call := range calls() {
		if strings.Contains(call, "BatchMode=yes") {
			look = call
			break
		}
	}
	assert.Contains(t, look, "PubkeyAcceptedKeyTypes=-sk-*", "the first look left no key out")

	// A look.
	_, err = manager.Sessions("t")
	require.NoError(t, err)
	all := calls()
	assert.NotContains(t, all[len(all)-1], "PubkeyAcceptedKeyTypes")
	for _, call := range all {
		if !strings.Contains(call, "BatchMode=yes") {
			assert.NotContains(t, call, "PubkeyAcceptedKeyTypes", "a link left a key out")
		}
	}
}

func TestALookNobodyAskedForGivesWayToASignIn(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	manager, _ := sshManager(t, srv, sshd.Config(), nil)
	m := newMux(t, manager)
	cfg, err := manager.find("t")
	require.NoError(t, err)
	leave := manager.gate(cfg).Enter(context.Background())
	require.NotNil(t, leave)

	done := make(chan error, 1)
	go func() {
		_, err := manager.Follow(m, "t")
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("the look did not wait for the sign-in")
	case <-time.After(300 * time.Millisecond):
	}
	assert.Zero(t, sshd.Logins(), "the look signed in beside the link")
	leave()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(wait):
		t.Fatal("the look never ran after the sign-in")
	}
	assert.Equal(t, 1, sshd.Logins())
}

func TestALookThatWasOutWhileTheUserDisconnectedShowsNothing(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	userSession(t, srv)
	manager, _ := sshManager(t, srv, sshd.Config(), nil)
	m := newMux(t, manager)
	cfg, err := manager.find("t")
	require.NoError(t, err)
	// The look waits behind a sign-in, so the test can disconnect the host before the host answers it.
	leave := manager.gate(cfg).Enter(context.Background())
	require.NotNil(t, leave)
	_, err = manager.Mirror(m, "t", "work")
	require.NoError(t, err)

	done := make(chan int, 1)
	go func() {
		made, err := manager.Follow(m, "t")
		assert.NoError(t, err)
		done <- len(made)
	}()
	select {
	case <-done:
		t.Fatal("the look did not wait for the sign-in")
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, manager.Disconnect("t"))
	require.True(t, m.Empty())
	leave()
	select {
	case made := <-done:
		assert.Zero(t, made, "the look showed a session of a host the user had left")
	case <-time.After(wait):
		t.Fatal("the look never ran after the sign-in")
	}
	assert.True(t, m.Empty())
}

func TestALookTheUserAskedForWaitsForASignInToo(t *testing.T) {
	sshd := sshtest.Start(t)
	srv := tmuxtest.NewServer(t, tmuxtest.Binaries(t)[0])
	manager, _ := sshManager(t, srv, sshd.Config(), nil)
	cfg, err := manager.find("t")
	require.NoError(t, err)
	leave := manager.gate(cfg).Enter(context.Background())
	require.NotNil(t, leave)

	done := make(chan error, 1)
	go func() {
		_, err := manager.Sessions("t")
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("the look did not wait for the sign-in")
	case <-time.After(300 * time.Millisecond):
	}
	assert.Zero(t, sshd.Logins(), "the look signed in beside the link")
	leave()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(wait):
		t.Fatal("the look never ran after the sign-in")
	}
	assert.Equal(t, 1, sshd.Logins())
}

func TestAHostOfAnSSHCommandIsReachedTheWayTheCommandReachedIt(t *testing.T) {
	sshd := sshtest.Start(t)
	config := sshd.Config()
	manager := New(Options{Owner: "one", Logf: t.Logf, ControlDir: filepath.Join(sshd.Dir, "gm")})
	t.Cleanup(func() { manager.Shutdown(time.Second) })

	_, err := manager.Sessions("t")
	require.Error(t, err, "nothing but the test's config knows a host t")

	h, ok := FromSSH([]string{"ssh", "-F", config, "t"})
	require.True(t, ok)
	require.True(t, manager.Note(h))
	_, err = manager.Sessions("t")
	assert.NoError(t, err, "the host answers through the options of the user's command")
	assert.Equal(t, 1, sshd.Logins())

	assert.False(t, manager.Note(Host{Name: "not a name"}), "a host that cannot be reached as written is not kept")
}
