package krl

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// workshop makes keys, certificates and KRLs with ssh-keygen in a directory of its own.
type workshop struct {
	t   *testing.T
	dir string
}

func newWorkshop(t *testing.T) *workshop {
	t.Helper()
	_, err := exec.LookPath("ssh-keygen")
	require.NoError(t, err, "these tests need ssh-keygen")
	return &workshop{t: t, dir: t.TempDir()}
}

func (w *workshop) path(name string) string { return filepath.Join(w.dir, name) }

// keygen runs ssh-keygen in the directory and fails the test when it fails.
func (w *workshop) keygen(args ...string) string {
	w.t.Helper()
	cmd := exec.Command("ssh-keygen", args...)
	cmd.Dir = w.dir
	out, err := cmd.CombinedOutput()
	require.NoError(w.t, err, "ssh-keygen %v: %s", args, out)
	return string(out)
}

// key makes a key pair. The public key is in name.pub.
func (w *workshop) key(name, kind string, bits int) {
	w.t.Helper()
	args := []string{"-q", "-N", "", "-C", name, "-f", name, "-t", kind}
	if bits > 0 {
		args = append(args, "-b", strconv.Itoa(bits))
	}
	w.keygen(args...)
}

// cert signs a copy of a public key. The certificate is in name-cert.pub.
func (w *workshop) cert(name, ca, key, id string, serial uint64) {
	w.t.Helper()
	w.write(name+".pub", w.read(key+".pub"))
	w.keygen("-q", "-s", ca, "-I", id, "-n", "host", "-z", strconv.FormatUint(serial, 10), "-h", name+".pub")
}

func (w *workshop) read(name string) []byte {
	w.t.Helper()
	text, err := os.ReadFile(w.path(name))
	require.NoError(w.t, err)
	return text
}

func (w *workshop) write(name string, text []byte) {
	w.t.Helper()
	require.NoError(w.t, os.WriteFile(w.path(name), text, 0o600))
}

// public reads the public key or the certificate of a file.
func (w *workshop) public(name string) ssh.PublicKey {
	w.t.Helper()
	key, _, _, _, err := ssh.ParseAuthorizedKey(w.read(name))
	require.NoError(w.t, err)
	return key
}

// krl makes a KRL of a specification. An empty ca names no CA.
func (w *workshop) krl(ca, spec string) []byte {
	w.t.Helper()
	w.write("spec", []byte(spec))
	args := []string{"-q", "-k", "-f", "made.krl"}
	if ca != "" {
		args = append(args, "-s", ca)
	}
	w.keygen(append(args, "spec")...)
	return w.read("made.krl")
}

// ask returns the answer of ssh-keygen for each file. It is not ok when ssh-keygen refuses the KRL.
func (w *workshop) ask(krl []byte, files []string) (revoked map[string]bool, ok bool) {
	w.t.Helper()
	w.write("asked.krl", krl)
	cmd := exec.Command("ssh-keygen", append([]string{"-Q", "-f", "asked.krl"}, files...)...)
	cmd.Dir = w.dir
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		require.ErrorAs(w.t, err, &exit)
		if exit.ExitCode() != 1 {
			require.Contains(w.t, string(exit.Stderr), "Invalid KRL file")
			return nil, false
		}
	}
	revoked = map[string]bool{}
	for line := range strings.Lines(string(out)) {
		name, answer := line[:strings.Index(line, " (")], line[strings.LastIndex(line, ": "):]
		require.Contains(w.t, []string{": ok\n", ": REVOKED\n"}, answer)
		revoked[name] = answer == ": REVOKED\n"
	}
	require.Len(w.t, revoked, len(files))
	return revoked, true
}

// compare checks that Parse and Revoked agree with ssh-keygen. It returns the files that are revoked.
func (w *workshop) compare(krl []byte, files []string) (revoked []string, ok bool) {
	w.t.Helper()
	want, ok := w.ask(krl, files)
	list, err := Parse(krl)
	if !ok {
		require.Error(w.t, err, "ssh-keygen refuses this KRL")
		require.Nil(w.t, list)
		return nil, false
	}
	require.NoError(w.t, err, "ssh-keygen takes this KRL")
	for _, name := range files {
		require.Equal(w.t, want[name], list.Revoked(w.public(name)), name)
		if want[name] {
			revoked = append(revoked, name)
		}
	}
	return revoked, true
}

// The wire types of SSH, for a KRL that ssh-keygen does not write.

func u32(n uint32) string { return string(binary.BigEndian.AppendUint32(nil, n)) }

func u64(n uint64) string { return string(binary.BigEndian.AppendUint64(nil, n)) }

func str(parts ...string) string {
	body := strings.Join(parts, "")
	return u32(uint32(len(body))) + body
}

func sect(kind byte, parts ...string) string { return string([]byte{kind}) + str(parts...) }

func file(sections ...string) []byte {
	header := magic + u32(formatVersion) + u64(0) + u64(0) + u64(0) + str() + str("a comment")
	return []byte(header + strings.Join(sections, ""))
}
