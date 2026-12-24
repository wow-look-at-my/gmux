package hostfile

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
)

func TestTheNewKindsOfKeyLookAsInOpenSSH(t *testing.T) {
	for _, name := range []string{"mldsa44_ed25519", "mldsa87_p384", "ecdsa384_sk"} {
		key := sshtest.MadeKey(t, name+".pub")
		first, picture, ok := strings.Cut(strings.TrimRight(string(sshtest.Made(t, name+".shown")), "\n"), "\n")
		require.True(t, ok)
		words := strings.Fields(first)
		assert.Equal(t, words[0], strconv.Itoa(Bits(key)))
		assert.Equal(t, words[1], Fingerprint(key, "sha256"))
		assert.Equal(t, words[3], "("+Type(key)+")")
		assert.Equal(t, picture, Picture(key, "sha256"))

		cert := sshtest.MadeKey(t, name+"-cert.pub")
		assert.Equal(t, Type(key)+"-CERT", Type(cert))
		assert.Equal(t, Fingerprint(key, "sha256"), Fingerprint(cert, "sha256"))

		// The line that ssh-keygen wrote is one this package reads and writes.
		line := "box " + strings.Join(strings.Fields(string(sshtest.Made(t, name+".pub")))[:2], " ")
		entries := Read(line, "file", "box")
		require.Len(t, entries, 1)
		assert.True(t, Same(entries[0].Key, key))
		assert.Equal(t, line, "box "+written(entries[0].Key))
		status, _ := Check(entries, key)
		assert.Equal(t, Known, status)
	}
}
