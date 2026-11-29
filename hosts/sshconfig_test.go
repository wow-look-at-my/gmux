package hosts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func TestTheSSHConfigNamesItsHosts(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	writeFile(t, config, strings.Join([]string{
		"# a comment",
		"Host web web.internal",
		"  HostName 10.0.0.5",
		"Host *.corp !bad gw?",
		"host=db",
		`Host "with space"`,
		"Include conf.d/*",
		"Match host web",
		"Host web",
	}, "\n"))
	writeFile(t, filepath.Join(dir, "conf.d", "lab"), "Host lab1 lab2\n\tUser me\n")
	assert.Equal(t, []string{"web", "web.internal", "db", "with space", "lab1", "lab2"}, SSHConfigHosts(config))
	assert.Empty(t, SSHConfigHosts(filepath.Join(dir, "missing")))
}

func TestAnIncludeThatIncludesItselfEnds(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	writeFile(t, config, "Host one\nInclude config\n")
	assert.Equal(t, []string{"one"}, SSHConfigHosts(config))
}

func TestTheManagerNamesAndDescribesHosts(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	writeFile(t, config, "Host web db\n")
	reg := Registry{Hosts: []Host{
		{Name: "box", Kind: "command", Via: []string{"docker", "exec", "-i", "box"}},
		{Name: "db", Dest: "admin@db"},
	}}
	m := New(Options{Registry: func() (Registry, error) { return reg, nil }, SSHConfig: config})
	assert.Equal(t, []string{"box", "db", "web"}, m.Names())
	assert.Equal(t, "box · docker exec -i box · not reached yet", m.Describe("box"))
	assert.Equal(t, "db · ssh admin@db · not reached yet", m.Describe("db"))
	assert.Equal(t, "web · ssh web · not reached yet", m.Describe("web"))
}
