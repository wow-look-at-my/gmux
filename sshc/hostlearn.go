// hostlearn.go takes the other keys a host says it has into the user's files, for UpdateHostKeys.

package sshc

import (
	"errors"
	"strings"

	"github.com/wow-look-at-my/go-tmux/internal/hostfile"
	"golang.org/x/crypto/ssh"

	"github.com/wow-look-at-my/go-tmux/sshc/wire"
)

const (
	hostKeysRequest = "hostkeys-00@openssh.com"
	proveRequest    = "hostkeys-prove-00@openssh.com"
)

// updates reports whether UpdateHostKeys takes new keys. Ask is no, as ssh asks only where it runs no command.
func (h *hostKeys) updates() bool {
	conf := h.s.conf
	switch strings.ToLower(conf.Value("updatehostkeys")) {
	case "yes", "true":
		return true
	case "":
		// By default ssh updates only files that nothing else keeps.
		dns := strings.ToLower(conf.Value("verifyhostkeydns"))
		return len(conf.List("userknownhostsfile")) == 0 && (dns == "" || dns == "no" || dns == "false")
	}
	return false
}

// learn passes the requests of a host on, except the one with its keys.
func (c *Conn) learn(h *hostKeys, on wire.Conn, requests <-chan *wire.Request) <-chan *wire.Request {
	takes := h.learns && len(h.own) > 0 && h.updates()
	out := make(chan *wire.Request)
	go func() {
		defer close(out)
		seen := false
		for request := range requests {
			if request.Type != hostKeysRequest {
				out <- request
				continue
			}
			if request.WantReply {
				_ = request.Reply(true, nil)
			}
			if seen || !takes {
				continue
			}
			seen = true
			go func() {
				if err := c.update(h, on, request.Payload); err != nil {
					h.s.o.logf("%s: the known_hosts file keeps its keys: %v", c.conf.Name, err)
				}
			}()
		}
	}()
	return out
}

// update compares the keys of a host with the files, has the host prove each new one, and writes them.
func (c *Conn) update(h *hostKeys, on wire.Conn, payload []byte) error {
	keys, err := h.offered(payload)
	if err != nil || len(keys) == 0 {
		return err
	}
	plan := hostfile.Plan(h.own, h.name, h.address, keys)
	if plan == nil {
		return nil
	}
	if len(plan.New) > 0 {
		if err := prove(on, plan); err != nil {
			return err
		}
	}
	return plan.Apply(c.conf.Yes("hashknownhosts"))
}

// offered reads the keys a host says it has, without the ones the config does not take.
func (h *hostKeys) offered(payload []byte) ([]ssh.PublicKey, error) {
	var keys []ssh.PublicKey
	for len(payload) > 0 {
		var next struct {
			Blob []byte
			Rest []byte `ssh:"rest"`
		}
		if err := ssh.Unmarshal(payload, &next); err != nil {
			return nil, err
		}
		payload = next.Rest
		key, err := ssh.ParsePublicKey(next.Blob)
		if _, cert := key.(*ssh.Certificate); err != nil || cert || !h.takes(key) {
			continue
		}
		for _, one := range keys {
			if hostfile.Same(one, key) {
				return nil, errors.New("the host lists a key two times")
			}
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// prove has the host sign with each new key. A key with a weak signature goes out of the plan.
func prove(on wire.Conn, plan *hostfile.Update) error {
	var request []byte
	for _, key := range plan.New {
		request = append(request, ssh.Marshal(struct{ Blob []byte }{key.Marshal()})...)
	}
	ok, answer, err := on.SendRequest(proveRequest, true, request)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the host does not prove that its keys are its own")
	}
	shown := ""
	if with, ok := on.(wire.AlgorithmsConnMetadata); ok {
		shown = with.Algorithms().HostKey
	}
	for _, key := range plan.New {
		var next struct {
			Blob []byte
			Rest []byte `ssh:"rest"`
		}
		var signature ssh.Signature
		if err := errors.Join(ssh.Unmarshal(answer, &next), ssh.Unmarshal(next.Blob, &signature)); err != nil {
			return err
		}
		answer = next.Rest
		if key.Type() == ssh.KeyAlgoRSA {
			strong := signature.Format == ssh.KeyAlgoRSASHA256 || signature.Format == ssh.KeyAlgoRSASHA512
			if kindOf(shown) != ssh.KeyAlgoRSA && !strong {
				plan.Drop(key)
				continue
			}
		}
		signed := ssh.Marshal(struct {
			Kind          string
			Session, Blob []byte
		}{proveRequest, on.SessionID(), key.Marshal()})
		if err := key.Verify(signed, &signature); err != nil {
			return err
		}
	}
	return nil
}
