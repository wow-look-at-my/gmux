// keychain.go opens a key file with the passphrase that the keychain of macOS has for it, for UseKeychain.

package sshc

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/pty"
	"golang.org/x/crypto/ssh/agent"
)

// appleAdd is Apple's ssh-add. The keychain gives the passphrases of ssh to no other program.
var appleAdd = "/usr/bin/ssh-add"

// keychainWait bounds the program while it asks nothing.
const keychainWait = 30 * time.Second

// caught is an agent that only keeps the key it is given.
type caught struct {
	agent.Agent
	mu  sync.Mutex
	raw any
}

func (c *caught) Add(key agent.AddedKey) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.raw = key.PrivateKey
	return nil
}

// fromKeychain opens a key file. A passphrase the keychain does not have is asked for, and the keychain keeps it.
func (s *signIn) fromKeychain(path string) (any, error) {
	dir, err := os.MkdirTemp("", "gk")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "a")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	defer ln.Close()
	keys := &caught{Agent: agent.NewKeyring()}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_ = agent.ServeAgent(keys, conn)
				conn.Close()
			}()
		}
	}()
	p, err := pty.Start(pty.Command{
		Path: appleAdd, Args: []string{"--apple-use-keychain", path}, Cols: 200, Rows: 24,
		Env: append(os.Environ(), "SSH_AUTH_SOCK="+socket, "SSH_ASKPASS_REQUIRE=never"),
	})
	if err != nil {
		return nil, err
	}
	defer p.Close()
	defer context.AfterFunc(s.ctx, p.Kill)()
	late := time.AfterFunc(keychainWait, p.Kill)
	defer late.Stop()
	var said []byte
	chunk := make([]byte, 1<<10)
	for {
		n, err := p.Read(chunk)
		said = append(said, chunk[:n]...)
		if asked := bytes.TrimRight(said, " "); bytes.HasSuffix(asked, []byte(":")) && bytes.Contains(asked, []byte("passphrase")) {
			late.Stop()
			if !s.asks() {
				return nil, errors.New("the keychain has no passphrase for " + path)
			}
			word, err := s.ask(s.ctx, "Enter passphrase for key '"+path+"': ", true)
			if err != nil {
				return nil, err
			}
			said = nil
			late.Reset(keychainWait)
			if _, err := p.Write([]byte(word + "\n")); err != nil {
				return nil, err
			}
		}
		if err != nil {
			break
		}
	}
	<-p.Done()
	keys.mu.Lock()
	defer keys.mu.Unlock()
	if keys.raw == nil {
		return nil, errors.New(strings.TrimSpace("the keychain opens no key for " + path + " " + string(said)))
	}
	return keys.raw, nil
}
