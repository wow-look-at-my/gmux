// forward.go has a control master open port forwards.

package sshmux

import (
	"context"
	"encoding/binary"
	"fmt"
)

// The kinds of a forward.
const (
	Local   = 1
	Remote  = 2
	Dynamic = 3
)

// socketPort stands in for the port of a host that is the path of a socket.
const socketPort = 0xfffffffe

// Place is one side of a forward: a host and a port, or the path of a socket.
type Place struct {
	Host string
	Port int
	Path string
}

func (p Place) append(body []byte) []byte {
	if p.Path != "" {
		return append(text(body, p.Path), words(socketPort)...)
	}
	return append(text(body, p.Host), words(uint32(p.Port))...)
}

// Forward asks the master of a socket for a forward. The master keeps it, and one that it has already is no error. port
// is the one the host picked for a remote forward that names none.
func Forward(ctx context.Context, socket string, kind uint32, listen, target Place) (port int, err error) {
	s, release, err := greet(ctx, socket)
	if err != nil {
		return 0, err
	}
	defer s.Close()
	defer release()
	if err := s.send(hello, words(version)); err != nil {
		return 0, err
	}
	if err := s.send(openForward, target.append(listen.append(words(request, kind)))); err != nil {
		return 0, err
	}
	answer, body, err := s.read()
	switch {
	case err != nil:
		return 0, err
	case answer == done:
		return 0, nil
	case answer == remotePort && len(body) >= 8:
		return int(binary.BigEndian.Uint32(body[4:])), nil
	case (answer == denied || answer == failure) && len(body) >= 8:
		return 0, fmt.Errorf("the control master: %s", body[8:])
	}
	return 0, fmt.Errorf("the control master answered with message %#x", answer)
}
