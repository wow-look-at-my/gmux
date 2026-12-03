package hosts

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/link"
)

func TestARegistryKeepsItsHosts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "hosts.json")
	r, err := Load(path)
	require.NoError(t, err, "a missing file is an empty registry")
	assert.Empty(t, r.Hosts)

	r.Put(Host{Name: "db", Dest: "admin@db.internal"})
	r.Put(Host{Name: "box", Kind: "command", Via: []string{"docker", "exec", "-i", "box"}})
	r.Put(Host{Name: "db", Dest: "root@db.internal"})
	require.NoError(t, r.Save(path))
	back, err := Load(path)
	require.NoError(t, err)
	require.Len(t, back.Hosts, 2)
	assert.Equal(t, "root@db.internal", back.Find("db").Dest, "a host of the same name replaces the old one")
	assert.True(t, back.Remove("box"))
	assert.False(t, back.Remove("box"))
	assert.Equal(t, Host{Name: "elsewhere"}, back.Find("elsewhere"), "a name nobody registered is an ssh destination")
}

func TestABrokenRegistryIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	_, err := Load(path)
	assert.Error(t, err)
	require.NoError(t, os.WriteFile(path, []byte(`{"hosts":[{"name":"local"}]}`), 0o600))
	_, err = Load(path)
	assert.Error(t, err)
}

func TestCheck(t *testing.T) {
	assert.NoError(t, Host{Name: "user@host.example:22"}.Check())
	assert.NoError(t, Host{Name: "box", Kind: "command", Via: []string{"docker", "exec", "-i", "box"}}.Check())
	for _, h := range []Host{
		{Name: ""}, {Name: "-oProxyCommand=x"}, {Name: "a b"}, {Name: "local"},
		{Name: "box", Kind: "command"}, {Name: "box", Kind: "telnet"}, {Name: "box", Session: "a b"},
	} {
		assert.Error(t, h.Check(), "%+v", h)
	}
}

func TestTransport(t *testing.T) {
	assert.Equal(t, link.Transport{Kind: "ssh", Dest: "db"}, Host{Name: "db"}.Transport())
	assert.Equal(t, link.Transport{Kind: "ssh", Dest: "me@db"}, Host{Name: "db", Dest: "me@db"}.Transport())
	assert.Equal(t, link.Transport{Kind: "local"}, Host{Name: "t", Kind: "local"}.Transport())
	// A gmux host compresses the stream itself, so ssh is told not to.
	assert.Equal(t, link.Transport{Kind: "ssh", Dest: "db", Options: []string{"-o", "Compression=no"}},
		Host{Name: "db", Gmux: true}.Transport())
	assert.Equal(t, []string{"-o", "Compression=no", "-o", "ControlMaster=auto"},
		Host{Name: "db", Gmux: true, OwnMaster: true}.Transport().Options[:4])
	assert.Equal(t, link.Transport{Kind: "command", Argv: []string{"docker", "exec", "-i", "box"}},
		Host{Name: "box", Kind: "command", Via: []string{"docker", "exec", "-i", "box"}}.Transport())
}

func TestTheCommandRunsTmuxInControlModeWithAnAnchor(t *testing.T) {
	h := &host{cfg: Host{Name: "db", Tmux: []string{"/opt/tmux", "-L", "x"}, Session: "work"}}
	assert.Equal(t, []string{"/opt/tmux", "-L", "x", "-u", "-C", "new-session", "-A", "-s", "work", "-n", "gmux",
		"/opt/tmux", "wait-for", "gmux-anchor"}, h.Command())
}

func TestDefaultFile(t *testing.T) {
	t.Serial("it sets GMUX_CONFIG in the process environment, which DefaultFile reads for every test")
	t.Setenv(FileEnv, "/somewhere/hosts.json")
	assert.Equal(t, "/somewhere/hosts.json", DefaultFile())
}
