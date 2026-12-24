// keyctl_linux.go holds kernelKeys.

package gss

import (
	"strings"

	"golang.org/x/sys/unix"
)

// kernelKeys asks the kernel this program runs on.
type kernelKeys struct{}

func (kernelKeys) anchor(name string, uid int) (int, error) {
	switch name {
	case "persistent":
		return unix.KeyctlInt(unix.KEYCTL_GET_PERSISTENT, uid, unix.KEY_SPEC_PROCESS_KEYRING, 0, 0)
	case "user":
		return unix.KEY_SPEC_USER_KEYRING, nil
	case "session", "legacy":
		return unix.KEY_SPEC_SESSION_KEYRING, nil
	case "process":
		return unix.KEY_SPEC_PROCESS_KEYRING, nil
	case "thread":
		return unix.KEY_SPEC_THREAD_KEYRING, nil
	}
	return 0, errAnchor
}

// search links a keyring to the process keyring. Without that link the kernel refuses to read the keys of the user keyring.
func (kernelKeys) search(ring int, kind, name string) (int, error) {
	link := 0
	if kind == "keyring" {
		link = unix.KEY_SPEC_PROCESS_KEYRING
	}
	return unix.KeyctlSearch(ring, kind, name, link)
}

func (kernelKeys) read(key int) ([]byte, error) {
	content := make([]byte, 4096)
	for {
		size, err := unix.KeyctlBuffer(unix.KEYCTL_READ, key, content, 0)
		if err != nil {
			return nil, err
		}
		if size <= len(content) {
			return content[:size], nil
		}
		content = make([]byte, size)
	}
}

func (kernelKeys) describe(key int) (kind, name string, err error) {
	text, err := unix.KeyctlString(unix.KEYCTL_DESCRIBE, key)
	if err != nil {
		return "", "", err
	}
	// The kernel writes type;uid;gid;permissions;description.
	kind, _, _ = strings.Cut(text, ";")
	return kind, text[strings.LastIndexByte(text, ';')+1:], nil
}
