// version.go holds exchangeVersions.

package wire

import (
	"bytes"
	"errors"
	"io"
)

const packageVersion = "SSH-2.0-gmux"

// exchangeVersions sends our version line and returns the host's.
func exchangeVersions(rw io.ReadWriter, versionLine []byte) ([]byte, error) {
	for _, c := range versionLine {
		if c < 32 {
			return nil, errors.New("ssh: junk character in version line")
		}
	}
	line := append(append([]byte(nil), versionLine...), '\r', '\n')
	if _, err := rw.Write(line); err != nil {
		return nil, err
	}
	return readVersion(rw)
}

// maxVersionStringBytes is the most of one line, as in OpenSSH. A line before the version can be long.
const maxVersionStringBytes = 8192

// maxPreVersionLines is how many other lines a host can send first.
const maxPreVersionLines = 1024

func readVersion(r io.Reader) ([]byte, error) {
	versionString := make([]byte, 0, 64)
	var ok bool
	var buf [1]byte

	for lines := 0; len(versionString) < maxVersionStringBytes && lines < maxPreVersionLines; {
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return nil, err
		}
		// Several servers send no \r before the \n.
		if buf[0] == '\n' {
			if !bytes.HasPrefix(versionString, []byte("SSH-")) {
				versionString = versionString[:0]
				lines++
				continue
			}
			ok = true
			break
		}
		// A comment after the version is part of the line, and of the session hash.
		versionString = append(versionString, buf[0])
	}

	if !ok {
		return nil, errors.New("ssh: overflow reading version string")
	}
	return bytes.TrimSuffix(versionString, []byte{'\r'}), nil
}
