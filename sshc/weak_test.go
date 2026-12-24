package sshc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
)

// notes keeps what the console shows. Nobody types on it.
type notes struct{ text []byte }

func (n *notes) Write(b []byte) (int, error) {
	n.text = append(n.text, b...)
	return len(b), nil
}

func (n *notes) Read([]byte) (int, error) { select {} }

func TestAKeyExchangeThatIsWeakIsToldOnlyWhereTheConfigWantsIt(t *testing.T) {
	sshd := sshtest.Start(t, "KexAlgorithms curve25519-sha256")
	for _, c := range []struct {
		lines []string
		told  bool
	}{
		{nil, true},
		{[]string{"WarnWeakCrypto yes"}, true},
		{[]string{"WarnWeakCrypto no"}, false},
		{[]string{"WarnWeakCrypto no-pq-kex"}, false},
		{[]string{"LogLevel error"}, false},
		{[]string{"KexAlgorithms curve25519-sha256"}, false},
	} {
		console := &notes{}
		_, err := dial(t, sshd.Config(c.lines...), "t", Options{Console: console})
		require.NoError(t, err)
		if c.told {
			assert.Contains(t, string(console.text), "not using a post-quantum key exchange", "%v", c.lines)
		} else {
			assert.Empty(t, string(console.text), "%v", c.lines)
		}
	}
}
