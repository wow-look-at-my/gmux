package hosts

import (
	"os"
	"path/filepath"
	"strings"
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

func TestAHostWithItsPortsHasAConnectionOfItsOwn(t *testing.T) {
	plain, ports := Host{Name: "db"}, Host{Name: "db", Forwards: true}
	assert.NotEqual(t, plain.masterKey(), ports.masterKey())
	assert.True(t, ports.Transport().Forwards)
	assert.Equal(t, "ssh db", reachedBy(plain))
	assert.Equal(t, "ssh db with its ports", reachedBy(ports))
	shared := Host{Name: "db", Share: true}
	assert.NotEqual(t, plain.masterKey(), shared.masterKey())
	assert.Equal(t, "ssh db on your own connection", reachedBy(shared))
	lent := Host{Name: "db", Lend: true}
	assert.NotEqual(t, plain.masterKey(), lent.masterKey())
	assert.Equal(t, "ssh db, lent to your ssh", reachedBy(lent))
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
	// Every ssh host has a master gmux owns, in gmux's own directory. The master of the user's config carries none.
	db := Host{Name: "db", controlDir: "/run/gm"}
	master := masterSocket("/run/gm", db.masterKey())
	assert.Equal(t, link.Transport{Kind: "ssh", Dest: "db", Master: master, Persist: masterPersist}, db.Transport())
	to := Host{Name: "db", Dest: "me@db", controlDir: "/run/gm"}
	assert.Equal(t, "me@db", to.Transport().Dest)
	assert.NotEqual(t, master, to.Transport().Master, "a host reached another way has another master")
	assert.Equal(t, link.Transport{Kind: "local"}, Host{Name: "t", Kind: "local"}.Transport())
	// A gmux host compresses the stream itself, so ssh is told not to.
	assert.Equal(t, []string{"-o", "Compression=no"}, Host{Name: "db", Gmux: true, controlDir: "/run/gm"}.Transport().Options)
	// A socket path that is too long leaves the host with no master, and each connection is one of its own.
	assert.Empty(t, Host{Name: "db", controlDir: "/" + strings.Repeat("d", maxMasterSocket)}.Transport().Master)
	assert.Equal(t, link.Transport{Kind: "command", Argv: []string{"docker", "exec", "-i", "box"}},
		Host{Name: "box", Kind: "command", Via: []string{"docker", "exec", "-i", "box"}}.Transport())
}

func TestTheCommandOfANamedTmuxFindsItsSessionByItsMark(t *testing.T) {
	h := &host{m: &Manager{o: Options{Owner: "one"}}, cfg: Host{Name: "db", Tmux: []string{"/opt/tmux", "-L", "x"}, Session: "work"}}
	argv := h.Command()
	require.Equal(t, []string{"sh", "-c"}, argv[:2])
	assert.Equal(t, []string{"gmux", "one", ""}, argv[3:], "the server, and the programs it runs there already")
	assert.Contains(t, argv[2], `exec '/opt/tmux' '-L' 'x' -u -C attach-session -t "$ts"`)
	assert.Contains(t, argv[2], `ts=$(place "$1" keys "$2")`, "a session with no mark is the user's, and holds the keeper only for a program a pane holds")
	assert.NotContains(t, argv[2], "set-option -s exit-unattached", "a tmux the user named can be the user's own server")
	assert.Contains(t, argv[2], `fresh "$1" work '/opt/tmux'`, "a session it makes has a name no user picks, and its anchor")
	assert.NotContains(t, argv[2], "new-session -A", "the keeper attaches to no session for its name")
}

func TestDefaultFile(t *testing.T) {
	t.Serial("it sets GMUX_CONFIG in the process environment, which DefaultFile reads for every test")
	t.Setenv(FileEnv, "/somewhere/hosts.json")
	assert.Equal(t, "/somewhere/hosts.json", DefaultFile())
}
