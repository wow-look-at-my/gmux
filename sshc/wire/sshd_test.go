package wire

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
	"golang.org/x/crypto/ssh"
)

// readSigner reads a private key file.
func readSigner(t *testing.T, path string) Signer {
	t.Helper()
	text, err := os.ReadFile(path)
	require.NoError(t, err)
	signer, err := ssh.ParsePrivateKey(text)
	require.NoError(t, err)
	return signer
}

// sshdConfig signs in to the sshd of a test, and takes no other host key.
func sshdConfig(t *testing.T, s *sshtest.Server) *ClientConfig {
	t.Helper()
	me, err := user.Current()
	require.NoError(t, err)
	return &ClientConfig{
		User:            me.Username,
		HostKeyCallback: FixedHostKey(readSigner(t, filepath.Join(s.Dir, "host")).PublicKey()),
		Auth:            []AuthMethod{PublicKeys(readSigner(t, s.Key))},
		Timeout:         10 * time.Second,
	}
}

func dialSSHD(t *testing.T, s *sshtest.Server, config *ClientConfig) *Client {
	t.Helper()
	client, err := Dial("tcp", "127.0.0.1:"+strconv.Itoa(s.Port), config)
	require.NoError(t, err, "the log of sshd: %s", sshdLog(s))
	t.Cleanup(func() { client.Close() })
	return client
}

func sshdLog(s *sshtest.Server) string {
	text, _ := os.ReadFile(filepath.Join(s.Dir, "sshd.log"))
	return string(text)
}

// testData has a part that compresses well and a part that does not.
func testData(size int) []byte {
	data := bytes.Repeat([]byte("the quick brown fox "), size/40+1)[:size/2]
	noise := make([]byte, size-len(data))
	_, _ = rand.Read(noise)
	return append(data, noise...)
}

// run starts a command on the host.
func run(t *testing.T, client *Client, command string) (Channel, <-chan uint32) {
	t.Helper()
	channel, requests, err := client.OpenChannel("session", nil)
	require.NoError(t, err)
	status := make(chan uint32, 1)
	go func() {
		defer close(status)
		for request := range requests {
			if request.Type == "exit-status" {
				var msg struct{ Status uint32 }
				_ = ssh.Unmarshal(request.Payload, &msg)
				status <- msg.Status
			}
			_ = request.Reply(true, nil)
		}
	}()
	ok, err := channel.SendRequest("exec", true, ssh.Marshal(struct{ Command string }{command}))
	require.NoError(t, err)
	require.True(t, ok)
	return channel, status
}

// echo sends data through cat on the host and compares what comes back.
func echo(t *testing.T, client *Client, size int) {
	t.Helper()
	channel, status := run(t, client, "cat")
	data := testData(size)
	sent := make(chan error, 1)
	go func() {
		_, err := channel.Write(data)
		if err == nil {
			err = channel.CloseWrite()
		}
		sent <- err
	}()
	got, err := io.ReadAll(channel)
	require.NoError(t, err)
	require.NoError(t, <-sent)
	require.True(t, bytes.Equal(data, got), "sent %d bytes and got %d others", len(data), len(got))
	exit, ok := <-status
	assert.True(t, ok, "the command ended with no status")
	assert.Zero(t, exit)
	_ = channel.Close()
}

const megabyte = 1 << 20

// query lists the algorithms of the installed OpenSSH.
func query(t *testing.T, what string) []string {
	t.Helper()
	out, err := exec.Command("ssh", "-Q", what).Output()
	require.NoError(t, err, "these tests need the ssh program")
	return strings.Fields(string(out))
}

func TestEveryKeyExchangeOfTheInstalledSSHWorks(t *testing.T) {
	good, weak := SupportedAlgorithms().KeyExchanges, InsecureAlgorithms().KeyExchanges
	for _, name := range query(t, "kex") {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, slices.Concat(good, weak), name)
			s := sshtest.Start(t, "KexAlgorithms "+name)
			config := sshdConfig(t, s)
			config.KeyExchanges = []string{name}
			client := dialSSHD(t, s, config)
			assert.Equal(t, name, client.Algorithms().KeyExchange)
			echo(t, client, megabyte)
		})
	}
}

func TestEveryCipherOfTheInstalledSSHWorks(t *testing.T) {
	good, weak := SupportedAlgorithms().Ciphers, InsecureAlgorithms().Ciphers
	for _, name := range query(t, "cipher") {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, slices.Concat(good, weak), name)
			s := sshtest.Start(t, "Ciphers "+name)
			config := sshdConfig(t, s)
			config.Ciphers = []string{name}
			client := dialSSHD(t, s, config)
			assert.Equal(t, name, client.Algorithms().Read.Cipher)
			assert.Equal(t, name, client.Algorithms().Write.Cipher)
			echo(t, client, megabyte)
		})
	}
}

func TestEveryMACOfTheInstalledSSHWorks(t *testing.T) {
	good, weak := SupportedAlgorithms().MACs, InsecureAlgorithms().MACs
	for _, name := range query(t, "mac") {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, slices.Concat(good, weak), name)
			ciphers := []string{CipherAES128CTR, InsecureCipherAES256CBC, InsecureCipherTripleDESCBC}
			s := sshtest.Start(t, "MACs "+name, "Ciphers "+strings.Join(ciphers, ","))
			for _, cipher := range ciphers {
				config := sshdConfig(t, s)
				config.Ciphers, config.MACs = []string{cipher}, []string{name}
				client := dialSSHD(t, s, config)
				assert.Equal(t, name, client.Algorithms().Read.MAC)
				assert.Equal(t, name, client.Algorithms().Write.MAC)
				echo(t, client, megabyte)
			}
		})
	}
}

// keysOf identifies the keys in use. New keys have another.
func keysOf(client *Client) *NegotiatedAlgorithms {
	return client.Conn.(*connection).transport.algorithms.Load()
}

func TestCompressionLastsOverKeyExchanges(t *testing.T) {
	s := sshtest.Start(t, "Compression yes")
	config := sshdConfig(t, s)
	config.Compressions = []string{CompressionZlibOpenSSH}
	config.RekeyThreshold = 100_000
	client := dialSSHD(t, s, config)
	assert.Equal(t, CompressionZlibOpenSSH, client.Algorithms().Read.Compression)
	assert.Equal(t, CompressionZlibOpenSSH, client.Algorithms().Write.Compression)
	before := keysOf(client)
	echo(t, client, 2*megabyte)
	assert.NotSame(t, before, keysOf(client), "there was no key exchange")

	// The host asks for new keys too.
	s = sshtest.Start(t, "Compression yes", "RekeyLimit 200K")
	config = sshdConfig(t, s)
	config.Compressions = []string{CompressionZlibOpenSSH, CompressionNone}
	client = dialSSHD(t, s, config)
	before = keysOf(client)
	echo(t, client, 2*megabyte)
	assert.NotSame(t, before, keysOf(client), "there was no key exchange")
}

func TestManySessionsLastOverKeyExchanges(t *testing.T) {
	s := sshtest.Start(t, "Compression yes", "MaxSessions 20")
	config := sshdConfig(t, s)
	config.Compressions = []string{CompressionZlibOpenSSH}
	config.RekeyThreshold = 200_000
	config.RekeyInterval = 20 * time.Millisecond
	client := dialSSHD(t, s, config)
	for i := range 8 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			echo(t, client, megabyte)
		})
	}
}

func TestKeysThatAreOldChange(t *testing.T) {
	s := sshtest.Start(t, "Compression yes")
	config := sshdConfig(t, s)
	config.Compressions = []string{CompressionZlibOpenSSH}
	config.RekeyInterval = 50 * time.Millisecond
	client := dialSSHD(t, s, config)
	for range 3 {
		before := keysOf(client)
		require.Eventually(t, func() bool {
			echo(t, client, 1000)
			return keysOf(client) != before
		}, 10*time.Second, 10*time.Millisecond, "the keys never changed")
	}
	echo(t, client, megabyte)

	// Keys that carry nothing stay, except that each change can leave some packets of its own.
	idle := func() bool {
		before := keysOf(client)
		time.Sleep(4 * config.RekeyInterval)
		return keysOf(client) == before
	}
	assert.Eventually(t, idle, 10*time.Second, time.Millisecond, "an idle connection exchanges keys forever")
}

func TestASmallThresholdLetsDataThrough(t *testing.T) {
	s := sshtest.Start(t)
	config := sshdConfig(t, s)
	config.RekeyThreshold = 1
	config.KeyExchanges = []string{KeyExchangeCurve25519}
	client := dialSSHD(t, s, config)
	echo(t, client, 100_000)
}

func TestASignatureNamesTheHostKey(t *testing.T) {
	const bound = "method publickey-hostbound-v00@openssh.com"
	for _, test := range []struct {
		binding HostBound
		bound   bool
	}{{HostBoundAuto, true}, {HostBoundAlways, true}, {HostBoundNever, false}} {
		s := sshtest.Start(t, "LogLevel DEBUG")
		config := sshdConfig(t, s)
		config.PublicKeyBinding = test.binding
		client := dialSSHD(t, s, config)
		echo(t, client, 1000)
		assert.Equal(t, test.bound, strings.Contains(sshdLog(s), bound), "binding %d", test.binding)
		assert.Equal(t, "0", string(client.Extensions()[extHostBound]))
	}
}

func TestAConnectionKnowsItsHandshake(t *testing.T) {
	s := sshtest.Start(t)
	config := sshdConfig(t, s)
	config.RekeyThreshold = 50_000
	var during HandshakeMetadata
	config.AuthCallback = func(now *ClientAuthContext) (AuthMethod, error) {
		during = now.Metadata
		assert.Equal(t, []string{"none"}, now.TriedMethods)
		assert.Contains(t, now.AllowedMethods, "publickey")
		return nil, nil
	}
	client := dialSSHD(t, s, config)
	echo(t, client, megabyte)

	for _, metadata := range []HandshakeMetadata{client, during} {
		key := readSigner(t, filepath.Join(s.Dir, "host")).PublicKey()
		require.Equal(t, key.Marshal(), metadata.HostKey().Marshal())
		hash, blob := metadata.HostKeyProof()
		assert.Equal(t, metadata.SessionID(), hash)
		sig := new(Signature)
		require.NoError(t, ssh.Unmarshal(blob, sig))
		assert.NoError(t, key.Verify(hash, sig), "the proof is not of the first key exchange")
		assert.Contains(t, string(metadata.Extensions()[extServerSigAlgs]), "ssh-ed25519")
	}
	assert.Equal(t, config.User, client.User())
	assert.Equal(t, "SSH-2.0-gmux", string(client.ClientVersion()))
	assert.Contains(t, string(client.ServerVersion()), "OpenSSH")
	assert.Equal(t, s.Port, client.RemoteAddr().(*net.TCPAddr).Port)
	assert.NotNil(t, client.LocalAddr())

	// A ping gets a pong, which the connection takes in silence.
	require.NoError(t, client.Ping([]byte("hello")))
	echo(t, client, 1000)
}

func TestAKeyTheHostRefusesIsNotTheEnd(t *testing.T) {
	s := sshtest.Start(t)
	config := sshdConfig(t, s)
	config.Auth = []AuthMethod{PublicKeysCallback(func() ([]Signer, error) {
		return []Signer{readSigner(t, s.Stranger()), readSigner(t, s.Key)}, nil
	})}
	echo(t, dialSSHD(t, s, config), 1000)

	config.Auth = []AuthMethod{PublicKeys(readSigner(t, s.Stranger()))}
	_, err := Dial("tcp", "127.0.0.1:"+strconv.Itoa(s.Port), config)
	assert.ErrorContains(t, err, "unable to authenticate, attempted methods [none publickey]")
}
