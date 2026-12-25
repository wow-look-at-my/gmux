// hostbased.go signs with a host key of this machine through ssh-keysign.

package sshhelper

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
)

const (
	keysignVersion = 2
	// keysignSocket is the descriptor the connection has in the helper.
	keysignSocket = 3
	defaultKeyDir = "/etc/ssh"
)

// hostKeyFiles are the public host keys, in the order ssh offers them.
var hostKeyFiles = []string{
	"ssh_host_ecdsa_key-cert.pub",
	"ssh_host_ed25519_key-cert.pub",
	"ssh_host_rsa_key-cert.pub",
	"ssh_host_mldsa44_ed25519_key-cert.pub",
	"ssh_host_mldsa87_p384_key-cert.pub",
	"ssh_host_ecdsa_key.pub",
	"ssh_host_ed25519_key.pub",
	"ssh_host_rsa_key.pub",
	"ssh_host_mldsa44_ed25519_key.pub",
	"ssh_host_mldsa87_p384_key.pub",
}

// HostKeys lists the public host keys of this machine, certificates first. An empty dir is /etc/ssh. A file that
// cannot be read is an error, which comes with the keys of the other files.
func HostKeys(dir string) ([]ssh.PublicKey, error) {
	if dir == "" {
		dir = defaultKeyDir
	}
	var keys []ssh.PublicKey
	var failed []error
	for _, name := range hostKeyFiles {
		path := filepath.Join(dir, name)
		line, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			failed = append(failed, err)
			continue
		}
		key, _, _, _, err := ssh.ParseAuthorizedKey(line)
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", path, err))
			continue
		}
		keys = append(keys, key)
	}
	return keys, errors.Join(failed...)
}

// SignHostbased has ssh-keysign sign data, a request for hostbased sign-in. key is the host key that data names.
// socket is the connection, whose own address has to have the host name in data. An empty helper is what Find returns.
func SignHostbased(ctx context.Context, helper string, socket int, key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	path, err := located(helper, keysignHelper)
	if err != nil {
		return nil, err
	}
	conn, err := duplicate(socket)
	if err != nil {
		return nil, fmt.Errorf("the socket for %s: %w", keysignHelper, err)
	}
	p, err := start(ctx, path, nil, conn)
	conn.Close()
	if err != nil {
		return nil, err
	}
	answer, err := p.ask(ssh.Marshal(struct {
		Version byte
		Socket  uint32
		Data    []byte
	}{keysignVersion, keysignSocket, data}))
	if err != nil {
		return nil, err
	}
	if answer[0] != keysignVersion {
		return nil, p.fail(fmt.Errorf("the helper speaks version %d, not %d", answer[0], keysignVersion))
	}
	var body struct{ Signature []byte }
	if err := ssh.Unmarshal(answer[1:], &body); err != nil {
		return nil, p.unreadable(err)
	}
	var sig ssh.Signature
	if err := ssh.Unmarshal(body.Signature, &sig); err != nil {
		return nil, p.fail(fmt.Errorf("the signature: %w", err))
	}
	if err := ssh.WithoutUserPresence(key).Verify(data, &sig); err != nil {
		return nil, p.fail(fmt.Errorf("the signature is not of the host key %s: %w", ssh.FingerprintSHA256(key), err))
	}
	if err := p.end(); err != nil {
		return nil, p.explain(err)
	}
	return &sig, nil
}

// duplicate is a second descriptor of a socket, which no other program inherits.
func duplicate(socket int) (*os.File, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	fd, err := unix.Dup(socket)
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(fd)
	return os.NewFile(uintptr(fd), "connection"), nil
}
