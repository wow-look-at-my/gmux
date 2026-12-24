package sshc

import (
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

func TestAKeyRevokedForEveryPortIsRefusedOnEachOne(t *testing.T) {
	sshd := sshtest.Start(t)
	pub := read(t, filepath.Join(sshd.Dir, "host.pub"))
	_, err := dial(t, sshd.Config("UserKnownHostsFile "+keep(t, at(sshd)+pub)), "t", Options{})
	require.NoError(t, err)

	console := &typed{}
	_, err = dial(t, sshd.Config("UserKnownHostsFile "+keep(t, at(sshd)+pub+"@revoked 127.0.0.1 "+pub)), "t", Options{Console: console})
	kindIs(t, err, Auth)
	assert.Contains(t, console.said(), "REVOKED HOST KEY")

	// The program answers for the name with no port only.
	script, err := filepath.Abs(filepath.Join("testdata", "revoked.sh"))
	require.NoError(t, err)
	console = &typed{}
	_, err = dial(t, sshd.Config("UserKnownHostsFile "+keep(t, at(sshd)+pub), "KnownHostsCommand "+script+" %H "+filepath.Join(sshd.Dir, "host.pub")), "t", Options{Console: console})
	kindIs(t, err, Auth)
	assert.Contains(t, console.said(), "REVOKED HOST KEY")
}

func TestNothingVouchesForAKeyThatIsRevoked(t *testing.T) {
	sshd := sshtest.Start(t)
	pub := read(t, filepath.Join(sshd.Dir, "host.pub"))
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pub))
	require.NoError(t, err)
	far := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 7), Port: 22}
	check := func(known string, vouched bool) error {
		conf, err := sshconf.Resolve(t.Context(), []string{
			"-F", "none", "-o", "CheckHostIP=yes", "-o", "UserKnownHostsFile=" + keep(t, known), "-o", "GlobalKnownHostsFile=none",
			"-o", "StrictHostKeyChecking=yes",
		}, "box")
		require.NoError(t, err)
		h, err := (&signIn{ctx: t.Context(), conf: conf, o: Options{Logf: t.Logf}}).hostKeys()
		require.NoError(t, err)
		_, err = h.algorithms()
		require.NoError(t, err)
		return h.check(far, key, vouched)
	}
	assert.Error(t, check("", false), "no file knows the key")
	assert.NoError(t, check("", true), "the DNS knows the key")
	assert.ErrorContains(t, check("@revoked box "+pub, true), "marked as revoked")
	assert.NoError(t, check("box "+pub, false))
	assert.ErrorContains(t, check("box "+pub+"@revoked 192.0.2.7 "+pub, false), "marked as revoked")
}

func TestTheDNSIsNotAskedAboutAHostWithAnAlias(t *testing.T) {
	sshd := sshtest.Start(t)
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(read(t, filepath.Join(sshd.Dir, "host.pub"))))
	require.NoError(t, err)
	// An address has no records, so this asks no server either way.
	for alias, asks := range map[string]bool{"": true, "-oHostKeyAlias=box": false} {
		args := slices.DeleteFunc([]string{"-F", "none", "-oVerifyHostKeyDNS=yes", alias}, func(arg string) bool { return arg == "" })
		conf, err := sshconf.Resolve(t.Context(), args, "192.0.2.7")
		require.NoError(t, err)
		h, err := (&signIn{ctx: t.Context(), conf: conf, o: Options{Logf: t.Logf}}).hostKeys()
		require.NoError(t, err)
		_, err = h.algorithms()
		require.NoError(t, err)
		assert.False(t, h.inDNS(key))
		assert.Equal(t, asks, h.dns, alias)
	}
}

func TestAKeyTheAgentHasIsNotGivenAgain(t *testing.T) {
	sshd := sshtest.Start(t)
	ring := &kept{Agent: agent.NewKeyring()}
	require.NoError(t, ring.Agent.Add(agent.AddedKey{PrivateKey: rawKey(t, sshd.Key), Comment: "mine"}))
	s := signIn{ctx: t.Context(), o: Options{Logf: t.Logf}}
	var err error
	s.conf, err = sshconf.Resolve(t.Context(), []string{"-F", sshd.Config("IdentityAgent "+serve(t, ring), "AddKeysToAgent yes")}, "t")
	require.NoError(t, err)
	give := func(path string) {
		signer, err := ssh.NewSignerFromKey(rawKey(t, path))
		require.NoError(t, err)
		s.lend(rawKey(t, path), signer.PublicKey(), path)
	}
	give(sshd.Key)
	assert.Nil(t, ring.added.Load())
	give(sshd.Stranger())
	if got := ring.added.Load(); assert.NotNil(t, got) {
		assert.Equal(t, sshd.Stranger(), got.Comment)
	}
}

func TestOnlyItsOwnNameSetsTheTimeOfAllChannels(t *testing.T) {
	for text, want := range map[string][2]time.Duration{
		"*=60":           {time.Minute, 0},
		"global=60":      {0, time.Minute},
		"glob*=60":       {0, 0},
		"*=60 global=30": {time.Minute, 30 * time.Second},
	} {
		conf, err := sshconf.Resolve(t.Context(), []string{"-F", "none", "-o", "ChannelTimeout=" + text}, "t")
		require.NoError(t, err)
		limit, err := timeouts(conf)
		require.NoError(t, err)
		assert.Equal(t, want, [2]time.Duration{limit("session"), limit(allChannels)}, text)
	}
}
