package hosts

import (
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

func TestAHostOfAnSSHCommandIsReachedTheWayTheCommandReachedIt(t *testing.T) {
	sshd := sshtest.Start(t)
	config := sshd.Config()
	manager := New(Options{Owner: "one", Logf: t.Logf})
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
