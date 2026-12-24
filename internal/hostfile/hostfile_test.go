package hostfile

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
)

// keygen runs the real ssh-keygen, which says what is right.
func keygen(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("ssh-keygen", args...).CombinedOutput()
	require.NoError(t, err, "%s", out)
	return string(out)
}

// newKey makes a key of a kind, and returns its public half and the file of that.
func newKey(t *testing.T, kind string) (ssh.PublicKey, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	keygen(t, "-q", "-t", kind, "-N", "", "-f", path)
	text, err := os.ReadFile(path + ".pub")
	require.NoError(t, err)
	key, _, _, _, err := ssh.ParseAuthorizedKey(text)
	require.NoError(t, err)
	return key, path + ".pub"
}

func put(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "known_hosts")
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

func written(key ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

func TestLinesNameHostsAsSSHReadsThem(t *testing.T) {
	key, _ := newKey(t, "ed25519")
	file := put(t, "# comment\n\n@odd box "+written(key)+"\nbox "+written(key)+" a comment\n*.example,!no.example "+written(key)+
		"\n[box]:* "+written(key)+"\nbroken line\nbox ssh-ed25519 AAAA\n@cert-authority ca.host "+written(key)+"\n")
	found := func(host string) []int {
		var out []int
		for _, entry := range Load([]string{file, file + ".gone"}, host) {
			out = append(out, entry.Line)
		}
		return out
	}
	assert.Equal(t, []int{4}, found("BOX"))
	assert.Equal(t, []int{5}, found("yes.example"))
	assert.Empty(t, found("no.example"))
	assert.Equal(t, []int{6}, found(Name("box", 2022)), "a pattern can stand for a port")
	assert.Equal(t, Authority, Load([]string{file}, "ca.host")[0].Marker)

	keygen(t, "-q", "-H", "-f", put(t, "box "+written(key)+"\n"))
	hashed := put(t, "box "+written(key)+"\n[box]:2022 "+written(key)+"\n")
	keygen(t, "-q", "-H", "-f", hashed)
	assert.Len(t, Load([]string{hashed}, "box"), 1, "a name ssh-keygen hashed")
	assert.Len(t, Load([]string{hashed}, "[box]:2022"), 1)
	assert.Empty(t, Load([]string{hashed}, "other"))
}

func TestWhatIsAddedSSHKeygenFinds(t *testing.T) {
	key, _ := newKey(t, "ecdsa")
	for _, hashed := range []bool{false, true} {
		file := put(t, "other "+written(key))
		require.NoError(t, Add(file, Name("Box.example", 2022), "192.0.2.9", key, hashed))
		text, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.Equal(t, !hashed, strings.Contains(string(text), "box.example"))
		assert.Contains(t, keygen(t, "-F", "[box.example]:2022", "-f", file), "found: line 2")
		assert.Contains(t, keygen(t, "-F", "192.0.2.9", "-f", file), "found")
		assert.Len(t, Load([]string{file}, "[box.example]:2022"), 1)
		assert.Len(t, Others([]string{file}, "[box.example]:2022", "192.0.2.9", key), 1)
	}
	assert.Error(t, Add(filepath.Join(t.TempDir(), "no", "file"), "box", "", key, false))
}

func TestAKeyIsNewKnownChangedOrDead(t *testing.T) {
	first, _ := newKey(t, "ed25519")
	second, _ := newKey(t, "ed25519")
	other, _ := newKey(t, "ecdsa")
	status := func(text string, key ssh.PublicKey) Status {
		got, _ := Check(Read(text, "file", "box"), key)
		return got
	}
	assert.Equal(t, New, status("else "+written(first), first))
	assert.Equal(t, Known, status("box "+written(second)+"\nbox "+written(first), first))
	assert.Equal(t, Changed, status("box "+written(second), first))
	assert.Equal(t, Changed, status("box "+written(other), first))
	assert.Equal(t, Dead, status("box "+written(first)+"\n@revoked * "+written(first), first))

	cert := &ssh.Certificate{Key: first, SignatureKey: second}
	assert.Equal(t, Known, status("@cert-authority * "+written(second), cert))
	assert.Equal(t, New, status("@cert-authority * "+written(other), cert))
	assert.Equal(t, New, status("box "+written(first), cert))
	assert.Equal(t, Dead, status("@cert-authority * "+written(second)+"\n@revoked * "+written(second), cert))
	assert.Equal(t, Dead, status("@cert-authority * "+written(second)+"\n@revoked * "+written(first), cert))
}

func TestTheKeysAHostSaysItHasReplaceTheOldOnes(t *testing.T) {
	kept, _ := newKey(t, "ed25519")
	old, _ := newKey(t, "ed25519")
	fresh, _ := newKey(t, "ecdsa")
	text := "# mine\nbox " + written(old) + "\nbox " + written(kept) + "\nelse " + written(func() ssh.PublicKey { k, _ := newKey(t, "ed25519"); return k }()) + "\n"
	file, second := put(t, text), put(t, "box "+written(old)+"\n")
	u := Plan([]string{file, second, file + ".gone"}, "box", "", []ssh.PublicKey{kept, fresh})
	require.NotNil(t, u)
	assert.Equal(t, []ssh.PublicKey{fresh}, u.New)
	assert.Len(t, u.Old, 2)
	require.NoError(t, u.Apply(false))
	got, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(text, "box "+written(old)+"\n", "", 1)+"box "+written(fresh)+"\n", string(got))
	got, err = os.ReadFile(second)
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(string(got)))
	before, err := os.ReadFile(file + ".old")
	require.NoError(t, err)
	assert.Equal(t, text, string(before))
	assert.Nil(t, Plan([]string{file}, "box", "", []ssh.PublicKey{kept, fresh}), "nothing is left to change")

	u = Plan([]string{put(t, "box "+written(kept)+"\n")}, "box", "", []ssh.PublicKey{kept, fresh})
	require.NotNil(t, u)
	u.Drop(fresh)
	require.NoError(t, u.Apply(true))
	assert.NotContains(t, func() string { b, _ := os.ReadFile(u.files[0]); return string(b) }(), written(fresh))
}

func TestAHostKeepsItsKeysWhereTheFirstFileCannotTakeTheNewOnes(t *testing.T) {
	old, _ := newKey(t, "ed25519")
	fresh, _ := newKey(t, "ecdsa")
	line := "box " + written(old) + "\n"
	real := put(t, line)
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(real, link))
	for _, first := range []string{link, filepath.Join(t.TempDir(), "gone")} {
		second := put(t, line)
		u := &Update{files: []string{first, second}, host: "box", keys: []ssh.PublicKey{fresh}}
		require.NoError(t, u.Apply(false))
		for _, file := range []string{real, second} {
			text, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.Equal(t, line, string(text), first)
		}
	}
}

func TestConnectionsThatChangeAFileTogetherLoseNoLine(t *testing.T) {
	old, _ := newKey(t, "ed25519")
	fresh, _ := newKey(t, "ecdsa")
	file := put(t, "box "+written(old)+"\n")
	var work sync.WaitGroup
	for i := range 40 {
		work.Go(func() { assert.NoError(t, Add(file, fmt.Sprintf("host%d", i), "", old, false)) })
	}
	for range 10 {
		work.Go(func() {
			u := &Update{files: []string{file}, host: "box", keys: []ssh.PublicKey{fresh}}
			assert.NoError(t, u.Apply(false))
		})
	}
	work.Wait()
	for i := range 40 {
		assert.Len(t, Load([]string{file}, fmt.Sprintf("host%d", i)), 1)
	}
	assert.Len(t, Load([]string{file}, "box"), 1)
}

func TestFilesSomebodyWroteByHandStay(t *testing.T) {
	kept, _ := newKey(t, "ed25519")
	fresh, _ := newKey(t, "ecdsa")
	for name, text := range map[string]string{
		"a pattern":       "b* " + written(kept),
		"three names":     "box,one,two " + written(kept),
		"an authority":    "@cert-authority box " + written(kept),
		"another address": "box,192.0.2.1 " + written(kept),
		"another name":    "box,one " + written(kept),
		"the name last":   "one,box " + written(kept),
	} {
		address := ""
		if name == "another address" {
			address = "192.0.2.2"
		}
		assert.Nil(t, Plan([]string{put(t, text+"\n")}, "box", address, []ssh.PublicKey{kept, fresh}), name)
	}
	// A new key can be one another host has.
	assert.NotNil(t, Plan([]string{put(t, "box "+written(kept)+"\nelse "+written(fresh)+"\n")}, "box", "", []ssh.PublicKey{kept, fresh}))
	// A key that goes must not be one another host still has.
	old, _ := newKey(t, "rsa")
	assert.Nil(t, Plan([]string{put(t, "box "+written(old)+"\nelse "+written(old)+"\n")}, "box", "", []ssh.PublicKey{fresh}))
	u := Plan([]string{put(t, "box "+written(kept)+"\n192.0.2.2 "+written(old)+"\n")}, "box", "192.0.2.2", []ssh.PublicKey{kept})
	require.NotNil(t, u)
	require.NoError(t, u.Apply(false))
	assert.Len(t, Load(u.files, "192.0.2.2"), 1)
}

func TestFingerprintsAndPicturesAreThoseOfSSHKeygen(t *testing.T) {
	for _, kind := range sshtest.Kinds(t) {
		key, file := newKey(t, kind)
		for _, hash := range []string{"sha256", "md5"} {
			want := strings.Split(strings.TrimRight(keygen(t, "-l", "-v", "-E", hash, "-f", file), "\n"), "\n")
			assert.Equal(t, strings.Fields(want[0])[1], Fingerprint(key, hash), kind)
			assert.Equal(t, strings.Join(want[1:], "\n"), Picture(key, hash), kind)
			assert.Contains(t, want[0], "("+Type(key)+")")
		}
	}
	assert.True(t, Loopback(&net.TCPAddr{IP: net.IPv6loopback}))
	assert.False(t, Loopback(&net.TCPAddr{IP: net.IPv4(192, 0, 2, 1)}))
}
