package sshhelper

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"

	"github.com/wow-look-at-my/go-tmux/internal/sshtest"
)

func newSigner(t *testing.T) (ed25519.PrivateKey, ssh.Signer) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	require.NoError(t, err)
	return key, signer
}

// certify makes a certificate of a key.
func certify(t *testing.T, key ssh.PublicKey) *ssh.Certificate {
	t.Helper()
	_, authority := newSigner(t)
	cert := &ssh.Certificate{Key: key, CertType: ssh.HostCert, ValidBefore: ssh.CertTimeInfinity,
		ValidPrincipals: []string{"host"}}
	require.NoError(t, cert.SignCert(rand.Reader, authority))
	return cert
}

func TestHostKeysListsTheCertificatesFirst(t *testing.T) {
	dir := t.TempDir()
	keys, err := HostKeys(dir)
	require.NoError(t, err)
	assert.Empty(t, keys)

	_, signer := newSigner(t)
	cert := certify(t, signer.PublicKey())
	write := func(name string, line []byte) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), line, 0o600))
	}
	write("ssh_host_ed25519_key.pub", ssh.MarshalAuthorizedKey(signer.PublicKey()))
	write("ssh_host_ed25519_key-cert.pub", ssh.MarshalAuthorizedKey(cert))
	keys, err = HostKeys(dir)
	require.NoError(t, err)
	require.Len(t, keys, 2)
	assert.Equal(t, cert.Marshal(), keys[0].Marshal())
	assert.Equal(t, signer.PublicKey().Marshal(), keys[1].Marshal())

	write("ssh_host_mldsa87_p384_key.pub", sshtest.Made(t, "mldsa87_p384.pub"))
	write("ssh_host_mldsa87_p384_key-cert.pub", sshtest.Made(t, "mldsa87_p384-cert.pub"))
	keys, err = HostKeys(dir)
	require.NoError(t, err)
	require.Len(t, keys, 4)
	assert.Equal(t, sshtest.MadeKey(t, "mldsa87_p384-cert.pub").Marshal(), keys[1].Marshal())
	assert.Equal(t, sshtest.MadeKey(t, "mldsa87_p384.pub").Marshal(), keys[3].Marshal())

	write("ssh_host_rsa_key.pub", []byte("not a key\n"))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "ssh_host_ecdsa_key.pub"), 0o700))
	keys, err = HostKeys(dir)
	require.ErrorContains(t, err, "ssh_host_rsa_key.pub")
	require.ErrorContains(t, err, "ssh_host_ecdsa_key.pub")
	assert.Len(t, keys, 4, "the other keys come with the error")
}

// connected is a connection whose own address is the path it returns.
func connected(t *testing.T) (conn *net.UnixConn, address string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ks")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "s"), Net: "unix"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	address = filepath.Join(dir, "c")
	conn, err = net.DialUnix("unix", &net.UnixAddr{Name: address, Net: "unix"}, server.Addr().(*net.UnixAddr))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn, address
}

func TestSignHostbasedHandsTheHelperTheConnection(t *testing.T) {
	key, signer := newSigner(t)
	helper, log := use(t, plan{Kind: keysignHelper, Keys: [][]byte{pkcs8(t, key)}})
	conn, address := connected(t)
	raw, err := conn.SyscallConn()
	require.NoError(t, err)
	data := []byte("a request from " + address)
	sign := func(key ssh.PublicKey, data []byte) (sig *ssh.Signature, err error) {
		require.NoError(t, raw.Control(func(fd uintptr) {
			sig, err = SignHostbased(t.Context(), helper, int(fd), key, data)
			waits, flagsErr := unix.FcntlInt(fd, unix.F_GETFL, 0)
			require.NoError(t, flagsErr)
			assert.NotZero(t, waits&unix.O_NONBLOCK, "the connection of the caller still has its deadlines")
		}))
		return sig, err
	}
	sig, err := sign(signer.PublicKey(), data)
	require.NoError(t, err)
	require.NoError(t, signer.PublicKey().Verify(data, sig))
	assert.Equal(t, []string{started(), sent([]byte{2}, num(3), str(data))}, log.lines())

	_, err = sign(certify(t, signer.PublicKey()), data)
	require.NoError(t, err, "a certificate has the signature of its key")

	_, other := newSigner(t)
	_, err = sign(other.PublicKey(), data)
	require.ErrorContains(t, err, "the signature is not of the host key")
	_, err = sign(signer.PublicKey(), []byte("a request from another host"))
	require.ErrorContains(t, err, "not a valid request")
	_, err = SignHostbased(t.Context(), helper, 1<<20, signer.PublicKey(), data)
	require.ErrorIs(t, err, unix.EBADF)
}

func TestAnAnswerOfSSHKeysignThatIsNoSignatureIsAnError(t *testing.T) {
	_, signer := newSigner(t)
	conn, _ := connected(t)
	raw, err := conn.SyscallConn()
	require.NoError(t, err)
	for says, answer := range map[string][]byte{
		"the helper speaks version 1, not 2": {1, 0, 0, 0, 0},
		"the answer is not readable":         {2, 0},
		"the signature":                      {2, 0, 0, 0, 0},
	} {
		helper, _ := use(t, plan{Kind: keysignHelper, Answer: answer})
		require.NoError(t, raw.Control(func(fd uintptr) {
			_, err = SignHostbased(t.Context(), helper, int(fd), signer.PublicKey(), []byte("data"))
		}))
		require.ErrorContains(t, err, says)
	}
}

func TestNobodyTouchesTheSecurityKeyOfThisMachine(t *testing.T) {
	key, data := sshtest.Untouched(t), []byte("data")
	signature, err := key.Sign(nil, data)
	require.NoError(t, err)
	helper, _ := use(t, plan{Kind: keysignHelper, Answer: append([]byte{2}, str(ssh.Marshal(signature))...)})
	conn, _ := connected(t)
	raw, err := conn.SyscallConn()
	require.NoError(t, err)
	require.NoError(t, raw.Control(func(fd uintptr) {
		_, err = SignHostbased(t.Context(), helper, int(fd), key.PublicKey(), data)
	}))
	require.NoError(t, err)
}

func TestFindTakesTheVariableOfSSHFirst(t *testing.T) {
	own, err := os.Executable()
	require.NoError(t, err)
	t.Setenv("SSH_SK_HELPER", own)
	path, err := Find("ssh-sk-helper")
	require.NoError(t, err)
	assert.Equal(t, own, path)
	t.Setenv("SSH_SK_HELPER", "/nonexistent/helper")
	_, err = Find("ssh-sk-helper")
	require.ErrorContains(t, err, "SSH_SK_HELPER")

	first, second := t.TempDir(), t.TempDir()
	dirs := []string{first, second}
	t.Setenv("SSH_SK_HELPER", "")
	_, err = findIn("ssh-sk-helper", dirs)
	require.ErrorContains(t, err, first)
	// A directory of that name is no helper.
	require.NoError(t, os.Mkdir(filepath.Join(first, "ssh-sk-helper"), 0o700))
	want := filepath.Join(second, "ssh-sk-helper")
	require.NoError(t, os.WriteFile(want, nil, 0o700))
	path, err = findIn("ssh-sk-helper", dirs)
	require.NoError(t, err)
	assert.Equal(t, want, path)
}
